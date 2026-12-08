package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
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

func TestProductTranscriptBatchDefaultOff(t *testing.T) {
	root := t.TempDir()
	packages := spa.NewFirstPartyPluginUI(root)
	legacyOnly := func(key string) (string, bool) {
		return "1", key == "OTTO_PRODUCT_GO_TRANSCRIPT_SEARCH"
	}
	if counter := installedProductTranscriptBatchCounter(t.Context(), packages, legacyOnly, root, nil); counter != nil {
		t.Fatal("selecting the legacy worker enabled the batch worker")
	}
}

func TestMountedProductTranscriptBatchMatchesNativePageAndAuthorizesFirst(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("causal worker fixture uses a POSIX interpreter")
	}
	root := t.TempDir()
	refuse := root + "/refuse-batch"
	file, frames := stageProductTranscriptFixture(t, root, func(calls string) []byte {
		return []byte(`#!/bin/sh
while IFS= read -r frame; do
  printf '%s\n' "$frame" >> '` + strings.ReplaceAll(calls, "'", "'\\''") + `'
  case "$frame" in
    *'"operation":"transcript_search_capabilities"'*)
      if [ -f '` + strings.ReplaceAll(refuse, "'", "'\\''") + `' ]; then
        printf '%s\n' '{"version":1,"error":"invalid transcript search input"}'
      else
        printf '%s\n' '{"version":1,"output":{"operation":"transcript_search_batch","max_rows":100,"max_row_bytes":4194304,"max_text_bytes":8388608,"max_frame_bytes":16777216}}'
      fi ;;
    *'"needle":"sentinel"'*) printf '%s\n' '{"version":1,"output":{"counts":[1,0,0]}}' ;;
    *'"rows":["tail\n'*) printf '%s\n' '{"version":1,"output":{"counts":[1]}}' ;;
    *'"operation":"transcript_search_batch"'*) printf '%s\n' '{"version":1,"output":{"counts":[2,1]}}' ;;
    *) exit 1 ;;
  esac
done
`)
	})
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root, "OTTO_PRODUCT_GO_TRANSCRIPT_BATCH_SEARCH=1")
		o.productTranscriptAttempt = func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 5*time.Second)
		}
	})
	ctx := context.Background()
	owner, ownerToken := seedAccount(t, f, "product-batch-owner", true)
	viewer, viewerToken := seedAccount(t, f, "product-batch-viewer", false)
	outsider, outsiderToken := seedAccount(t, f, "product-batch-outsider", false)
	for _, user := range []string{viewer.ID, outsider.ID} {
		if err := access.NewGrantsRepo(f.store).SetGrants(ctx, user, []access.Grant{{Feature: access.Product, Capability: access.View}}); err != nil {
			t.Fatal(err)
		}
	}
	workspacesRepo := workspaces.New(f.store)
	ws, err := workspacesRepo.Create(ctx, "batch fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspacesRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	story := productMountedDraft(t, f, ownerToken, ws.ID).Story
	base := "/api/v1/product/stories/" + story.ID + "/transcripts"
	large := strings.Repeat("x", (1<<20)-1) + "é LOCKOUT"
	for _, record := range []struct{ title, body, createdAt string }{
		{"First", "LOCKOUT lockout", "2026-11-01T00:03:00Z"},
		{"Large", large, "2026-11-01T00:02:00Z"},
		{"Tail", "lockout", "2026-11-01T00:01:00Z"},
	} {
		payload, err := json.Marshal(map[string]string{"title": record.title, "body": record.body})
		if err != nil {
			t.Fatal(err)
		}
		created := call(t, f.app.handler, http.MethodPost, base, string(payload), ownerToken, nil)
		status(t, created, http.StatusOK)
		var saved productrepo.ProductTranscript
		if err := json.Unmarshal(created.Body.Bytes(), &saved); err != nil || saved.Body != record.body {
			t.Fatalf("fixture save status %d: %v", created.Code, err)
		}
		if _, err := f.store.Writer.Exec(`UPDATE product_transcripts SET created_at=? WHERE id=?`, record.createdAt, saved.ID); err != nil {
			t.Fatal(err)
		}
	}
	search := base + "/search?q=LOCKOUT&limit=100&max_matches=3"
	status(t, call(t, f.app.handler, http.MethodGet, search, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, f.app.handler, http.MethodGet, search, "", outsiderToken, nil), http.StatusForbidden)
	if _, err := os.Stat(frames); !os.IsNotExist(err) {
		t.Fatal("an unauthorized route reached the capability handshake", err)
	}

	type searchPage = productrepo.ProductTranscriptPage[productrepo.ProductTranscriptMatch]
	oracle := func(cursor *string) searchPage {
		t.Helper()
		page, err := productrepo.New(f.store).SearchTranscripts(ctx, story.ID, "LOCKOUT", 100, 3, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	checkPage := func(path string, want searchPage) string {
		t.Helper()
		w := call(t, f.app.handler, http.MethodGet, path, "", viewerToken, nil)
		status(t, w, http.StatusOK)
		expected, err := json.Marshal(want)
		if err != nil || w.Body.String() != string(expected) {
			t.Fatalf("search page %s, want %s: %v", w.Body.String(), expected, err)
		}
		return w.Body.String()
	}
	first := oracle(nil)
	if len(first.Items) != 2 || first.Items[1].BodyBytes <= 1<<20 || first.NextCursor == nil {
		t.Fatalf("unexpected native fixture page %+v", first)
	}
	next := oracle(first.NextCursor)
	if len(next.Items) != 1 || next.Items[0].Title != "Tail" || next.NextCursor != nil {
		t.Fatalf("unexpected native cursor page %+v", next)
	}
	checkPage(search, first)
	checkPage(search+"&cursor="+*first.NextCursor, next)
	causal := call(t, f.app.handler, http.MethodGet, base+"/search?q=sentinel&limit=100&max_matches=3", "", viewerToken, nil)
	status(t, causal, http.StatusOK)
	var witness searchPage
	if err := json.Unmarshal(causal.Body.Bytes(), &witness); err != nil || len(witness.Items) != 1 || witness.Items[0].Title != "First" || witness.Items[0].MatchCount != 1 {
		t.Fatal("authorized route did not accept the causal worker result", causal.Body.String(), err)
	}
	if native, err := productrepo.New(f.store).SearchTranscripts(ctx, story.ID, "sentinel", 100, 3, nil); err != nil || len(native.Items) != 0 {
		t.Fatal("causal worker result overlaps native behavior", native, err)
	}
	priorFrames, err := os.ReadFile(frames)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(priorFrames), "\n"), "\n")
	if len(lines) != 6 || !strings.Contains(lines[0], "transcript_search_capabilities") || strings.Contains(lines[0], "rows") {
		t.Fatalf("unexpected negotiated transcript frame count %d", len(lines))
	}
	var firstFrame struct {
		Input struct {
			Rows   []string `json:"rows"`
			Folded bool     `json:"folded"`
		} `json:"input"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &firstFrame); err != nil || !firstFrame.Input.Folded || len(firstFrame.Input.Rows) != 3 ||
		firstFrame.Input.Rows[0] != "first\nlockout lockout" || firstFrame.Input.Rows[1] != "large\n"+strings.ToLower(large) || firstFrame.Input.Rows[2] != "tail\nlockout" {
		t.Fatal("the worker did not receive authorized complete rows in scan order", err)
	}
	if err := os.WriteFile(refuse, nil, 0600); err != nil {
		t.Fatal(err)
	}
	checkPage(search, first)
	refusedFrames, err := os.ReadFile(frames)
	if err != nil || string(refusedFrames) != string(priorFrames)+lines[0]+"\n" {
		t.Fatal("a worker declining capability received transcript content", err)
	}
	changed, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := changed.WriteString("# no longer attested\n"); err != nil {
		_ = changed.Close()
		t.Fatal(err)
	}
	if err := changed.Close(); err != nil {
		t.Fatal(err)
	}
	checkPage(search, first)
	if got, err := os.ReadFile(frames); err != nil || string(got) != string(refusedFrames) {
		t.Fatal("unattested worker received another frame", err)
	}
}
