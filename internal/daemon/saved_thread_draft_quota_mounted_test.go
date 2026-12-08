package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedSavedDraftCapExpiryAndCompetingWindow(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "otto.db")
	ledger := seedMCPReleaseProfile(t, path, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			('quota-owner','quota-owner','disabled','Owner',0,'2025-12-01T00:00:00Z'),
			('quota-admin','quota-admin','disabled','Admin',0,'2025-12-01T00:00:00Z');
			INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('quota-ws','Quota workspace','/fixture/quota','2025-12-01T00:00:00Z');
			INSERT INTO workspace_members(workspace_id,user_id,role) VALUES ('quota-ws','quota-owner','editor'),('quota-ws','quota-admin','admin');
			INSERT INTO user_feature_grants(user_id,feature,capability) VALUES ('quota-owner','agents','edit'),('quota-admin','agents','edit');
			INSERT INTO agent_runtime_sessions
			 (id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,last_seq)
			VALUES ('quota-target','quota-ws','codex','Draft target','/fixture/quota',1,'quota-owner',
			'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z',18);`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?)
			INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at)
			SELECT printf('cap-%03d',i),'quota-ws','codex','Quota sibling','/fixture/quota',1,'quota-owner',
			'2025-12-01T00:00:00Z','2025-12-01T00:00:00Z' FROM n`, savedDraftActiveLimit)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		_, err = tx.ExecContext(ctx, `INSERT INTO runtime_composer_drafts
			(user_id,workspace_id,session_id,revision,payload_json,updated_at)
			SELECT 'quota-owner','quota-ws',id,1,'{"text":"stored quota fixture"}',?
			FROM agent_runtime_sessions WHERE id LIKE 'cap-%'`, now)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO runtime_composer_drafts
			(user_id,workspace_id,session_id,revision,payload_json,updated_at) VALUES
			('quota-owner','quota-ws','quota-target',9,'{"text":"expired fixture"}',0),
			('quota-admin','quota-ws','quota-target',3,'{"text":"separate person draft"}',?)`, now)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	repo := auth.New(store)
	issue := func(id string) string {
		t.Helper()
		token, err := repo.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	owner, admin := issue("quota-owner"), issue("quota-admin")
	router := newRouter()
	mountSavedClosedThreads(router, store, repo, access.NewGrantsRepo(store))
	const thread = "/api/v1/runtime-sessions/quota-target"
	const draft = thread + "/draft"
	const history = thread + "/events?after_sequence=0"

	before := call(t, router, http.MethodGet, history, "", owner, nil)
	status(t, before, http.StatusOK)
	readExpired := func() {
		t.Helper()
		reply := call(t, router, http.MethodGet, draft, "", owner, nil)
		status(t, reply, http.StatusOK)
		if got := jsonBody(t, reply); !reflect.DeepEqual(got, map[string]any{"revision": float64(10), "draft": nil}) {
			t.Fatalf("expired draft should expose a new tombstone revision: %s", reply.Body.String())
		}
	}
	readExpired()
	attachment := savedDraftAttachment{MIME: "application/pdf", Name: "fixture.pdf", DataBase64: base64.StdEncoding.EncodeToString([]byte("%PDF-1.7\n"))}
	put := func(attachment savedDraftAttachment) string {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"revision": 10, "draft": map[string]any{"text": "private quota fixture", "images": []savedDraftAttachment{attachment}}})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	status(t, call(t, router, http.MethodPut, draft, put(attachment), owner, nil), http.StatusRequestEntityTooLarge)
	readExpired()
	if _, err := store.Writer.ExecContext(ctx, `UPDATE runtime_composer_drafts SET updated_at=0
		WHERE user_id='quota-owner' AND workspace_id='quota-ws' AND session_id='cap-001'`); err != nil {
		t.Fatal(err)
	}
	wrong := attachment
	wrong.MIME = "image/png"
	status(t, call(t, router, http.MethodPut, draft, put(wrong), owner, nil), http.StatusBadRequest)
	readExpired()
	success := call(t, router, http.MethodPut, draft, put(attachment), owner, nil)
	status(t, success, http.StatusOK)
	saved := jsonBody(t, success)
	content, _ := saved["draft"].(map[string]any)
	if saved["revision"] != float64(11) || content["text"] != "private quota fixture" ||
		!reflect.DeepEqual(content["images"], []any{map[string]any{"mime": "application/pdf", "name": attachment.Name, "data_base64": attachment.DataBase64}}) {
		t.Fatalf("valid attachment was not saved under the expired revision: %s", success.Body.String())
	}
	status(t, call(t, router, http.MethodPut, draft, put(attachment), owner, nil), http.StatusConflict)
	readBack := call(t, router, http.MethodGet, draft, "", owner, nil)
	status(t, readBack, http.StatusOK)
	if !bytes.Equal(success.Body.Bytes(), readBack.Body.Bytes()) {
		t.Fatal("competing old revision changed the draft")
	}
	other := call(t, router, http.MethodGet, draft, "", admin, nil)
	status(t, other, http.StatusOK)
	witness := jsonBody(t, other)
	otherDraft, _ := witness["draft"].(map[string]any)
	if witness["revision"] != float64(3) || otherDraft["text"] != "separate person draft" {
		t.Fatalf("draft write crossed person scope: %s", other.Body.String())
	}
	after := call(t, router, http.MethodGet, history, "", owner, nil)
	status(t, after, http.StatusOK)
	if !bytes.Equal(before.Body.Bytes(), after.Body.Bytes()) || mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatal("ordinary draft operations changed the saved transcript or migration ledger")
	}
}
