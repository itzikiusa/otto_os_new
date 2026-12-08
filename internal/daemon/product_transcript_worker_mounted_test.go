package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestMountedProductSavedTranscriptSearchUsesAttestedWorker(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("causal worker fixture uses a POSIX interpreter")
	}
	root := t.TempDir()
	file, calls := stageProductSearchFixture(t, root)
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root, "OTTO_PRODUCT_GO_TRANSCRIPT_SEARCH=1")
		// This fixture verifies signed admission and a causal worker result. The
		// shell's cold launch time under a test runner is a separate concern.
		o.productTranscriptAttempt = func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 5*time.Second)
		}
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "product-transcript-owner", true)
	viewer, viewerToken := seedAccount(t, f, "product-transcript-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "product-transcript-outsider", false)
	grants := access.NewGrantsRepo(f.store)
	for _, user := range []string{viewer.ID, outsider.ID} {
		if err := grants.SetGrants(ctx, user, []access.Grant{{Feature: access.Product, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	workspaceRepo := workspaces.New(f.store)
	ws, err := workspaceRepo.Create(ctx, "Saved Product search", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaceRepo.ReplaceMembers(ctx, ws.ID, []workspaces.SetMemberEntry{
		{UserID: owner.ID, Role: workspaces.Admin}, {UserID: viewer.ID, Role: workspaces.Viewer},
	}); err != nil {
		t.Fatal(err)
	}
	draft := productMountedDraft(t, f, ownerToken, ws.ID)
	base := "/api/v1/product/stories/" + draft.Story.ID + "/transcripts"
	saved := call(t, f.app.handler, http.MethodPost, base, `{"title":"Review","body":"Lockout café"}`, ownerToken, nil)
	status(t, saved, http.StatusOK)
	var transcript productrepo.ProductTranscript
	if err := json.Unmarshal(saved.Body.Bytes(), &transcript); err != nil || transcript.ID == "" {
		t.Fatal(saved.Body.String(), err)
	}
	search := base + "/search?q=LOCKOUT&limit=3&max_matches=5"
	status(t, call(t, f.app.handler, http.MethodGet, search, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodGet, search, "", outsiderToken, nil), http.StatusForbidden)
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("an unauthorized request started the worker", err)
	}
	checkSearch := func(want uint64) {
		t.Helper()
		w := call(t, f.app.handler, http.MethodGet, search, "", viewerToken, nil)
		status(t, w, http.StatusOK)
		var page productrepo.ProductTranscriptPage[productrepo.ProductTranscriptMatch]
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 ||
			page.Items[0].ID != transcript.ID || page.Items[0].MatchCount != want ||
			page.Items[0].BodyBytes != int64(len(transcript.Body)) || page.NextCursor != nil ||
			strings.Contains(w.Body.String(), `"body":`) {
			t.Fatal(w.Body.String(), err)
		}
	}
	checkSearch(2) // The fixture deliberately differs from native's exact count of one.
	wantFrame := "{\"version\":1,\"input\":{\"text\":\"review\\nlockout café\",\"needle\":\"lockout\",\"folded\":true,\"budget\":5}}\n"
	if got, err := os.ReadFile(calls); err != nil || string(got) != wantFrame {
		t.Fatal("expected exactly one bounded worker frame", string(got), err)
	}
	changed, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(changed, "# changed bytes\n"); err != nil {
		t.Fatal(err)
	}
	if err = changed.Close(); err != nil {
		t.Fatal(err)
	}
	checkSearch(1)
	if got, err := os.ReadFile(calls); err != nil || string(got) != wantFrame {
		t.Fatal("invalid selection executed or replayed", string(got), err)
	}
	reopened := call(t, f.app.handler, http.MethodGet, "/api/v1/product/transcripts/"+transcript.ID, "", viewerToken, nil)
	status(t, reopened, http.StatusOK)
	if reopened.Body.String() != saved.Body.String() {
		t.Fatal("search changed the saved record", saved.Body.String(), reopened.Body.String())
	}
	list := call(t, f.app.handler, http.MethodGet, base, "", viewerToken, nil)
	status(t, list, http.StatusOK)
	var all []productrepo.ProductTranscript
	if err := json.Unmarshal(list.Body.Bytes(), &all); err != nil || len(all) != 1 || all[0].ID != transcript.ID {
		t.Fatal("saved transcript duplicated or lost", list.Body.String(), err)
	}
}

func TestProductTranscriptWorkerStockDeadline(t *testing.T) {
	before := time.Now()
	attempt, cancel := beginProductTranscriptWorkerAttempt(context.Background())
	defer cancel()
	deadline, ok := attempt.Deadline()
	if !ok || deadline.Before(before.Add(250*time.Millisecond)) || deadline.After(time.Now().Add(250*time.Millisecond)) {
		t.Fatalf("unexpected Product worker deadline: %v", deadline)
	}
}

func TestProductTranscriptWorkerAcceptsInstalledArtifact(t *testing.T) {
	root := os.Getenv("OTTO_TEST_PRODUCT_TRANSCRIPT_ACTIVE_ROOT")
	if root == "" {
		t.Skip("requires a sealed installed Product package fixture")
	}
	packages := spa.NewFirstPartyPluginUI(root)
	temporary := t.TempDir()
	attempt, cancel := beginProductTranscriptWorkerAttempt(t.Context())
	defer cancel()
	result := runProductTranscriptWorker(attempt, packages, temporary, productTranscriptInput{
		Text: "review\nlockout café", Needle: "lockout", Folded: true, Budget: 5,
	})
	if !result.ok || result.count != 1 {
		t.Fatalf("installed Product worker did not return the exact count: %+v (attempt %v)", result, attempt.Err())
	}
}

func stageProductSearchFixture(t *testing.T, root string) (string, string) {
	t.Helper()
	return stageProductTranscriptFixture(t, root, func(calls string) []byte {
		script := "#!/bin/sh\nIFS= read -r frame || exit 1\nprintf '%s\\n' \"$frame\" >> '" +
			strings.ReplaceAll(calls, "'", "'\\''") + "'\nprintf '%s\\n' '{\"version\":1,\"output\":2}'\n"
		return []byte(script)
	})
}

func stageProductTranscriptFixture(t *testing.T, root string, executableData func(calls string) []byte) (string, string) {
	t.Helper()
	const version = "v0.0.1"
	asset := "otto-plugin-product-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := filepath.Join(root, "product", "versions", version)
	file, calls := filepath.Join(dir, asset), filepath.Join(root, "calls")
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, value []byte, mode os.FileMode) string {
		t.Helper()
		if err := os.WriteFile(path, value, mode); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(value)
		return hex.EncodeToString(sum[:])
	}
	executable := write(file, executableData(calls), 0700)
	uiAsset := write(filepath.Join(dir, "ui", "entry.mjs"), []byte("export {};\n"), 0600)
	ui := write(filepath.Join(dir, "ui", "manifest.json"),
		[]byte(`{"schema":1,"plugin":"product","routes":[],"assets":{"entry.mjs":"`+uiAsset+`"}}`), 0600)
	descriptor, err := json.Marshal(map[string]any{
		"schema": 1, "plugin": "product", "version": version, "os": runtime.GOOS, "arch": runtime.GOARCH,
		"host_abi": 1, "worker_protocol": 1, "tools": []string{},
		"executable": map[string]string{"file": asset, "sha256": executable},
		"ui":         map[string]string{"manifest": "ui/manifest.json", "sha256": ui},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest := write(filepath.Join(dir, "otto-plugin.json"), descriptor, 0600)
	active, err := json.Marshal(map[string]any{
		"version": version, "asset": asset, "sha256": executable,
		"package": map[string]string{"manifest": "otto-plugin.json", "sha256": manifest, "archive_sha256": executable},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "product", "active.json"), active, 0600)
	return file, calls
}
