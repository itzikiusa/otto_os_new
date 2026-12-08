package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

type agentArchiveRouteSink struct{ spans []telemetry.SpanRecord }

func (*agentArchiveRouteSink) Enabled() bool                   { return true }
func (s *agentArchiveRouteSink) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }

func TestMountedAgentsArchivedConversationWorker(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("archive witness uses a POSIX worker fixture")
	}
	const genuineDigest = "7b62bde13803cfffe7e74ff387bf635dc3e981d6234929947127bcfc28fcbfbf"
	for _, arm := range []struct{ name, active string }{
		{"causal-selection-and-refusal", ""},
		{"pinned-real-agents-rc19", os.Getenv("OTTO_TEST_AGENTS_ACTIVE_ROOT")},
	} {
		t.Run(arm.name, func(t *testing.T) {
			root := arm.active
			genuine := arm.name == "pinned-real-agents-rc19"
			if genuine {
				if root == "" {
					t.Skip("set OTTO_TEST_AGENTS_ACTIVE_ROOT for the real known package")
				}
				selected, ok := spa.NewFirstPartyPluginUI(root).ResolveActive("agents")
				if !ok || selected.Worker.SHA256 != genuineDigest {
					t.Fatal("the genuine Agents activation does not match its frozen worker digest")
				}
			} else {
				root = t.TempDir()
			}

			f := integrated(t, func(_ *state.Store, o *BootOptions) {
				o.Secrets = secrets.NewFileStore(t.TempDir())
				o.Environment = append(o.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+root, "OTTO_ENABLE_AGENTS_ARCHIVE_WORKER=1")
			})
			ctx := context.Background()
			admin, _ := seedAccount(t, f, "agent-archive-admin", true)
			owner, token := seedAccount(t, f, "agent-archive-owner", false)
			viewer, other := seedAccount(t, f, "agent-archive-other", false)
			for _, user := range []string{owner.ID, viewer.ID} {
				if err := access.NewGrantsRepo(f.store).SetGrants(ctx, user, []access.Grant{{Feature: access.Agents, Capability: access.View}}); err != nil {
					t.Fatal(err)
				}
			}
			work := workspaces.New(f.store)
			ws, err := work.Create(ctx, "Archive fixture", t.TempDir(), admin.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, user := range []string{owner.ID, viewer.ID} {
				if err := work.SetMember(ctx, ws.ID, user, workspaces.Viewer); err != nil {
					t.Fatal(err)
				}
			}
			repo := sessionsrepo.New(f.store)
			row, err := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent,
				Provider: "claude", Title: "Saved configuration", CWD: ws.RootPath, CreatedBy: owner.ID,
				Meta: json.RawMessage(`{"user_settings":{"projection_marker":"must-not-leave-host"}}`)})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(ws.RootPath, "archive.jsonl")
			var archive bytes.Buffer
			for i := range 4 {
				if _, err := fmt.Fprintf(&archive, "{\"type\":\"user\",\"uuid\":\"user-%d\",\"message\":{\"content\":\"saved turn %d\"}}\n", i, i); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, archive.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			for _, err := range []error{repo.SetProviderSession(ctx, row.ID, "fixture-provider-session"),
				repo.SetTranscriptPath(ctx, row.ID, path), repo.UpdateStatus(ctx, row.ID, sessionmodel.Exited),
				repo.SetArchived(ctx, row.ID, true)} {
				if err != nil {
					t.Fatal(err)
				}
			}
			saved, err := repo.Get(ctx, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.app.telemetry.service.Configure(ctx, telemetry.DefaultConfig()); err != nil {
				t.Fatal(err)
			}
			sink := &agentArchiveRouteSink{}
			actual := telemetryrequest.Wrap(f.app.handler, func() telemetry.SpanSink { return sink })
			route := "/api/v1/sessions/" + row.ID + "/transcript?limit=2"
			marker := filepath.Join(t.TempDir(), "worker-frames")
			callAndTrace := func(url, bearer string, want int, operation string) []byte {
				t.Helper()
				sink.spans = nil
				w := call(t, actual, http.MethodGet, url, "", bearer, nil)
				status(t, w, want)
				states := []string{}
				for _, span := range sink.spans {
					if span.Name == "plugin.agents.archive_page" {
						states = append(states, span.Status)
					}
				}
				expected := []string{}
				if operation != "" {
					expected = append(expected, operation)
				}
				if !reflect.DeepEqual(states, expected) {
					t.Fatalf("archive operation state %v want %v", states, expected)
				}
				return bytes.Clone(w.Body.Bytes())
			}
			if genuine {
				callAndTrace(route, "", 401, "")
				callAndTrace(route, other, 403, "")
				raw := callAndTrace(route, token, 200, "ok")
				if !bytes.Contains(raw, []byte("saved turn 3")) {
					t.Fatal(string(raw))
				}
			} else {
				native := callAndTrace(route, token, 200, "error")
				var page transcript.Transcript
				if err := json.Unmarshal(native, &page); err != nil || len(page.Turns) != 2 || !page.HasEarlier {
					t.Fatal(string(native), err)
				}
				valid := fmt.Sprintf(`{"version":1,"output":{"indices":[1,2],"cursor":%q,"has_earlier":true}}`, page.Cursor)
				executable := stageAgentsPagerFixture(t, root, marker, valid)
				callAndTrace(route, "", 401, "")
				callAndTrace(route, other, 403, "")
				callAndTrace(route+"&before=invalid", token, 400, "")
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatal("denied or malformed request reached worker", err)
				}
				if out := callAndTrace(route, token, 200, "ok"); !bytes.Equal(out, native) {
					t.Fatal(string(out), string(native))
				}
				data, err := os.ReadFile(marker)
				if err != nil || bytes.Count(data, []byte("\n")) != 1 ||
					bytes.Contains(data, []byte("saved turn")) || bytes.Contains(data, []byte(token)) ||
					bytes.Contains(data, []byte("must-not-leave-host")) || bytes.Contains(data, []byte(path)) {
					t.Fatal("expected one numeric frame without host content", string(data), err)
				}
				var request struct {
					Version int                         `json:"version"`
					Input   transcript.ArchivePageInput `json:"input"`
				}
				if err := json.Unmarshal(data, &request); err != nil || request.Version != 1 ||
					request.Input.Limit != 2 || request.Input.ByteBudget != transcript.PageBytesBudget ||
					request.Input.LineBudget != 0 || len(request.Input.Turns) != 3 {
					t.Fatal("wrong worker projection input", string(data), err)
				}
				for offset, row := range request.Input.Turns {
					if row[0] != uint64(offset+1) || row[1] == 0 || row[2] != 0 {
						t.Fatal("wrong numeric archive bounds", request.Input.Turns)
					}
				}
				invalid := fmt.Sprintf(`{"version":1,"output":{"indices":[0,2],"cursor":%q,"has_earlier":true}}`, page.Cursor)
				stageAgentsPagerFixture(t, root, marker, invalid)
				if out := callAndTrace(route, token, 200, "error"); !bytes.Equal(out, native) {
					t.Fatal(string(out), string(native))
				}
				old, err := os.ReadFile(executable)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(executable, append(old, []byte("# changed after attestation\n")...), 0700); err != nil {
					t.Fatal(err)
				}
				if out := callAndTrace(route, token, 200, "error"); !bytes.Equal(out, native) {
					t.Fatal(string(out), string(native))
				}
				if frames, err := os.ReadFile(marker); err != nil || bytes.Count(frames, []byte("\n")) != 2 {
					t.Fatal("tampered selection ran or an allowed request replayed", string(frames), err)
				}
			}
			got, err := repo.Get(ctx, row.ID)
			if err != nil || !reflect.DeepEqual(got, saved) || f.app.sessions.IsLive(row.ID) {
				t.Fatal("projection changed saved identity/settings or started a provider", got, err)
			}
		})
	}
}

func stageAgentsPagerFixture(t *testing.T, root, marker, output string) string {
	t.Helper()
	const version = "v0.0.1"
	asset := "otto-plugin-agents-" + runtime.GOOS + "-" + runtime.GOARCH
	dir := filepath.Join(root, "agents", "versions", version)
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, content []byte, mode os.FileMode) string {
		t.Helper()
		if err := os.WriteFile(name, content, mode); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		return hex.EncodeToString(sum[:])
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	executable := filepath.Join(dir, asset)
	script := "#!/bin/sh\nIFS= read -r frame || exit 1\nprintf '%s\\n' \"$frame\" >> " + quote(marker) +
		"\nprintf '%s\\n' " + quote(output) + "\n"
	workerSHA := write(executable, []byte(script), 0700)
	uiAsset := write(filepath.Join(dir, "ui", "entry.mjs"), []byte("export {};\n"), 0600)
	ui := write(filepath.Join(dir, "ui", "manifest.json"),
		[]byte(`{"schema":1,"plugin":"agents","assets":{"entry.mjs":"`+uiAsset+`"}}`), 0600)
	descriptor, err := json.Marshal(map[string]any{
		"schema": 1, "plugin": "agents", "version": version, "os": runtime.GOOS, "arch": runtime.GOARCH, "host_abi": 1, "worker_protocol": 1,
		"executable": map[string]string{"file": asset, "sha256": workerSHA}, "ui": map[string]string{"manifest": "ui/manifest.json", "sha256": ui},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifest := write(filepath.Join(dir, "otto-plugin.json"), descriptor, 0600)
	active, err := json.Marshal(map[string]any{
		"version": version, "asset": asset, "sha256": workerSHA,
		"package": map[string]string{"manifest": "otto-plugin.json", "sha256": manifest, "archive_sha256": workerSHA},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(root, "agents", "active.json"), active, 0600)
	return executable
}
