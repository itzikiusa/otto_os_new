//go:build darwin && arm64

package daemon

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/state"
)

const savedPackageOldSHA = "ea5c0f9f938869049695b36de9e75ccd0075d0e35675a27ebf0dc9945915ddbd"
const savedPackageCandidateSHA = "300fe0153baaa25c8914b64a72916f98af36c6f5108465fee19d7b5961d361fe"
const savedPackageFakeSHA = "98b1d10e20deb5fff9be708e277d3884cd49db479098a9efff5d7cf0d6d93e5f"
const savedPackageUIManifestSHA = "26e4f841329bac7c4ec7b5113bc5e601360aab320f9aad8d4d97852e8c401fb5"

func TestMountedSavedThreadSelectedWorkerAndFakeCodex(t *testing.T) {
	if os.Getenv("OTTO_TEST_SAVED_THREAD_PACKAGE") != "1" {
		t.Skip("requires assigned private native fixture slot and exact artifact pins")
	}
	old := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_OLD", savedPackageOldSHA)
	candidate := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_CANDIDATE", savedPackageCandidateSHA)
	fake := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_FAKE", savedPackageFakeSHA)
	manifest := checkSavedPackageFile(t, "OTTO_TEST_SAVED_THREAD_UI", savedPackageUIManifestSHA)
	for _, arm := range []struct {
		name             string
		worker, manifest []byte
		digest           string
		ready            bool
	}{
		{"retained-worker-decline", old, manifest, savedPackageOldSHA, false},
		{"cumulative-worker-accept", candidate, manifest, savedPackageCandidateSHA, true},
	} {
		t.Run(arm.name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			path := filepath.Join(root, "otto.db")
			fixtureFake := filepath.Join(root, "otto-fake-codex")
			if err := os.WriteFile(fixtureFake, fake, 0o500); err != nil {
				t.Fatal(err)
			}
			ws := filepath.Join(root, "workspace")
			if err := os.Mkdir(ws, 0o700); err != nil {
				t.Fatal(err)
			}
			ledger := seedSavedWorkerContinuation(t, path, ws)
			store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			pluginRoot := savedWorkerTestPackage(t, root, arm.worker, arm.digest, arm.manifest)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			options := privateFixtureBootOptions(t)
			options.apiOrigin = "http://" + listener.Addr().String()
			options.Environment = append(options.Environment, "OTTO_FIRST_PARTY_PLUGIN_DIR="+pluginRoot)
			var prepared atomic.Int32
			options.SavedThreadPackage = &SavedThreadPackageOptions{TempDir: root, PrepareCodex: func(_ context.Context, s SavedThreadResume) (PreparedSavedCodex, error) {
				if s.ID != "retained" || s.Owner != "owner" || s.Workspace != "ws" || s.NativeThreadID != "fake-th-saved" || s.CWD != ws {
					t.Error("provider preparation did not receive the stored routing")
				}
				prepared.Add(1)
				return PreparedSavedCodex{Program: fixtureFake, CWD: ws, Version: "fixture", Args: []string{"app-server"},
					Environment: []string{"HOME=" + root, "TMPDIR=" + root, "CODEX_HOME=" + root, "OTTO_FAKE_STATE_DIR=" + root,
						"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C"}}, nil
			}}
			app, err := newApplication(ctx, store, options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			tokens := auth.New(store)
			owner, err := tokens.Issue(ctx, "owner")
			if err != nil {
				t.Fatal(err)
			}
			other, err := tokens.Issue(ctx, "other")
			if err != nil {
				t.Fatal(err)
			}
			const route = "/api/v1/runtime-sessions/retained"
			status(t, call(t, app.handler, http.MethodPost, route+"/reopen", "{}", other, nil), http.StatusForbidden)
			if prepared.Load() != 0 {
				t.Fatal("a denied caller reached provider preparation")
			}
			reopened := call(t, app.handler, http.MethodPost, route+"/reopen", "{}", owner, nil)
			if !arm.ready {
				status(t, reopened, http.StatusConflict)
				if !strings.Contains(reopened.Body.String(), "does not support Codex resume planning") || prepared.Load() != 0 {
					t.Fatal("legacy worker did not cleanly decline ahead of provider work")
				}
				got := call(t, app.handler, http.MethodGet, route, "", owner, nil)
				status(t, got, http.StatusOK)
				if decodeSavedContinuation(t, got)["status"] != "closed" {
					t.Fatal("declined resume changed the saved row")
				}
				return
			}
			status(t, reopened, http.StatusOK)
			got := decodeSavedContinuation(t, reopened)
			for key, want := range map[string]any{"id": "retained", "created_by": "owner", "workspace_id": "ws", "native_thread_id": "fake-th-saved",
				"status": "idle", "last_sequence": float64(501)} {
				if got[key] != want {
					t.Fatalf("resume changed %s", key)
				}
			}

			sub := app.eventBus.Subscribe()
			defer sub.Close()
			prompt := call(t, app.handler, http.MethodPost, route+"/prompt", `{"text":"OTTO_FAKE: reply deterministic-continuation","delivery":"queue"}`, owner, nil)
			status(t, prompt, http.StatusAccepted)
			turn := decodeSavedContinuation(t, prompt)
			if turn["turn_id"] == "" || turn["turn_id"] == "old-turn" || turn["sequence"] != float64(502) || prepared.Load() != 1 {
				t.Fatal("normal Send did not admit exactly one resumed turn")
			}
			read, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			for {
				frame, err := sub.Recv(read)
				if err != nil {
					t.Fatal(err)
				}
				event, ok := frame.(events.AgentRuntimeEvent)
				if !ok {
					continue
				}
				if event.SessionID != "retained" || event.OwnerID != "owner" || event.WorkspaceID != "ws" {
					t.Fatal("structured socket event changed its visibility subject")
				}
				var wire map[string]any
				if err := json.Unmarshal(event.Event, &wire); err != nil {
					t.Fatal(err)
				}
				if wire["type"] != "turn.terminal" {
					continue
				}
				if wire["turn_id"] != turn["turn_id"] || wire["status"] != "completed" {
					t.Fatal("unexpected provider terminal")
				}
				break
			}
			history := call(t, app.handler, http.MethodGet, route+"/events?after_sequence=0", "", owner, nil)
			status(t, history, http.StatusOK)
			raw := history.Body.String()
			if strings.Count(raw, `"text":"deterministic-continuation"`) != 1 || !strings.Contains(raw, `"id":"old-item"`) {
				t.Fatal("saved timeline lost retained items or added duplicate provider output")
			}
			status(t, call(t, app.handler, http.MethodGet, route+"/events?after_sequence=501", "", other, nil), http.StatusForbidden)
			var rows int
			if err := store.Reader.QueryRow("SELECT COUNT(*) FROM agent_runtime_sessions").Scan(&rows); err != nil || rows != 1 ||
				mcpReleaseLedgerWitness(t, store.Reader) != ledger {
				t.Fatal("candidate added a new Thread or changed the release ledger")
			}
		})
	}
}

func checkSavedPackageFile(t *testing.T, env, want string) []byte {
	t.Helper()
	path := os.Getenv(env)
	if !filepath.IsAbs(path) {
		t.Fatalf("missing explicit %s", env)
	}
	data, err := os.ReadFile(path)
	sum := sha256.Sum256(data)
	if err != nil || hex.EncodeToString(sum[:]) != want {
		t.Fatalf("artifact pin mismatch for %s", env)
	}
	return data
}

func savedWorkerTestPackage(t *testing.T, root string, worker []byte, digest string, ui []byte) string {
	t.Helper()
	const version = "v0.9.6-rc.1"
	const artifact = "otto-plugin-threads-darwin-arm64"
	pluginRoot := filepath.Join(root, "selected")
	dir := filepath.Join(pluginRoot, "threads", "versions", version)
	if err := os.MkdirAll(filepath.Join(dir, "ui"), 0o700); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"schema":1,"plugin":"threads","version":"` + version + `","os":"darwin","arch":"arm64","host_abi":1,
		"worker_protocol":1,"executable":{"file":"` + artifact + `","sha256":"` + digest + `"},
		"ui":{"manifest":"ui/manifest.json","sha256":"` + savedPackageUIManifestSHA + `"},"tools":["thread_list","list_thread_flows"]}`
	sum := sha256.Sum256([]byte(descriptor))
	manifestSHA := hex.EncodeToString(sum[:])
	selector := `{"version":"` + version + `","asset":"` + artifact + `","sha256":"` + digest + `",
		"package":{"manifest":"otto-plugin.json","sha256":"` + manifestSHA + `","archive_sha256":"` + manifestSHA + `"}}`
	for _, item := range []struct {
		path string
		body []byte
		mode os.FileMode
	}{
		{filepath.Join(dir, artifact), worker, 0o500},
		{filepath.Join(dir, "otto-plugin.json"), []byte(descriptor), 0o600},
		{filepath.Join(dir, "ui", "manifest.json"), ui, 0o600},
		{filepath.Join(pluginRoot, "threads", "active.json"), []byte(selector), 0o600},
	} {
		if err := os.WriteFile(item.path, item.body, item.mode); err != nil {
			t.Fatal(err)
		}
	}
	return pluginRoot
}

func seedSavedWorkerContinuation(t *testing.T, path, ws string) string {
	t.Helper()
	return seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		for _, statement := range []struct {
			query string
			args  []any
		}{
			{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			 ('owner','owner','disabled','Owner',0,'2025-12-01T00:00:00Z'),('other','other','disabled','Other',0,'2025-12-01T00:00:00Z')`, nil},
			{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Workspace',?,'2025-12-01T00:00:00Z')`, []any{ws}},
			{`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','owner','editor'),('ws','other','editor')`, nil},
			{`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('owner','agents','edit'),('other','agents','edit')`, nil},
			{`INSERT INTO agent_runtime_sessions
			  (id,workspace_id,provider,title,cwd,model,effort,native_thread_id,closed,created_by,created_at,last_active_at,last_seq,seq_reserved)
			  VALUES ('retained','ws','codex','Saved Thread',?,'fake-model','high','fake-th-saved',1,'owner',
			     '2025-12-01T00:00:00Z','2025-12-01T00:00:00Z',40,500)`, []any{ws}},
			{`INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			  ('retained','provider_thread','thread',1,'{"native_thread_id":"fake-th-saved","updated_at":"2025-12-01T00:00:00Z"}'),
			  ('retained','turn','old-turn',39,'{"id":"old-turn","ordinal":1,"status":"completed","started_at":null,"completed_at":null}'),
			  ('retained','turn_item','old-item',40,'{"id":"old-item","ordinal":1,"turn_id":"old-turn","status":"completed","type":"assistant_message","text":"old reply","message_id":"old-item","streaming":false,"updated_at":"2025-12-01T00:00:00Z"}')`, nil},
		} {
			if _, err := tx.Exec(statement.query, statement.args...); err != nil {
				return err
			}
		}
		return nil
	})
}
