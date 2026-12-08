//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/state"
)

func TestMountedSavedThreadAttachmentPreview(t *testing.T) {
	ctx := context.Background()
	profile := t.TempDir()
	db := filepath.Join(profile, "otto.db")
	const stamp = "2025-12-01T00:00:00Z"
	const item = `{"id":"prompt-1","turn_id":"turn-1","ordinal":1,"status":"completed","type":"user_message","text":"synthetic attachment history","attachments":[{"id":"retained.pdf","kind":"file","mime":"application/pdf","name":"retained.pdf"},{"id":"missing.pdf","kind":"file","mime":"application/pdf","name":"missing.pdf"},{"id":"alias.pdf","kind":"file","mime":"application/pdf"},{"id":"hardlink.pdf","kind":"file","mime":"application/pdf"},{"id":"wrong.pdf","kind":"file","mime":"application/pdf"}]}`
	ledger := seedMCPReleaseProfile(t, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES
			('owner','owner','disabled','Owner',0,'`+stamp+`'),('member','member','disabled','Member',0,'`+stamp+`');
			INSERT INTO workspaces(id,name,root_path,created_at) VALUES('shared','Shared','/fixture/shared','`+stamp+`');
			INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','owner','editor'),('shared','member','viewer');
			INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('owner','agents','edit'),('member','agents','view');
			INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,closed,created_by,created_at,last_active_at,last_seq,parent_id) VALUES
			 ('attachments','shared','codex','Retained','/fixture/shared',1,'owner','`+stamp+`','`+stamp+`',2,NULL),
			 ('active','shared','codex','Active','/fixture/shared',0,'owner','`+stamp+`','`+stamp+`',2,'attachments');
			INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			 ('attachments','turn','turn-1',1,'{"id":"turn-1","ordinal":1,"status":"completed","started_at":null,"completed_at":null}'),
			 ('active','go_continuation','control',0,'{"generation":"fixture-generation","phase":"ready"}');`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json) VALUES
			('attachments','turn_item','prompt-1',2,?),('active','turn_item','prompt-1',2,?)`, item, item)
		return err
	})
	store, err := state.OpenExistingProfile(ctx, db, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	attachments := filepath.Join(profile, "runtime-attachments")
	files := filepath.Join(attachments, "attachments")
	activeFiles := filepath.Join(attachments, "active")
	for _, dir := range []string{files, activeFiles} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pdf := []byte("%PDF-1.7\nsynthetic retained document")
	outside := filepath.Join(t.TempDir(), "outside.pdf")
	for file, data := range map[string][]byte{
		filepath.Join(files, "retained.pdf"):       pdf,
		filepath.Join(files, "unreferenced.pdf"):   pdf,
		filepath.Join(files, "wrong.pdf"):          []byte("synthetic bad MIME"),
		filepath.Join(activeFiles, "retained.pdf"): pdf,
		outside: pdf,
	} {
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(files, "alias.pdf")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(files, "hardlink.pdf")); err != nil {
		t.Fatal(err)
	}

	tokens := auth.New(store)
	router := newRouter()
	mountSavedClosedThreads(router, store, tokens, access.NewGrantsRepo(store))
	issue := func(user string) string {
		t.Helper()
		token, err := tokens.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	owner, member := issue("owner"), issue("member")
	const route = "/api/v1/runtime-sessions/attachments"
	const preview = route + "/attachments/"
	const linkedPreview = "/api/v1/runtime-sessions/active/attachments/retained.pdf"
	const detail = route + "/items/prompt-1"
	const history = route + "/events?after_sequence=0&tail_turns=1&compact=true"
	snapshot := func() string {
		t.Helper()
		w := call(t, router, http.MethodGet, history, "", owner, nil)
		status(t, w, http.StatusOK)
		if !strings.Contains(w.Body.String(), `"id":"missing.pdf"`) {
			t.Fatalf("missing file's attachment row absent from compact history: %s", w.Body.String())
		}
		return w.Body.String()
	}
	before := snapshot()
	full := call(t, router, http.MethodGet, detail, "", owner, nil)
	status(t, full, http.StatusOK)
	if full.Body.String() != item {
		t.Fatal("expanded saved attachment row changed")
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := call(t, router, method, preview+"retained.pdf", "", owner, nil)
		status(t, w, http.StatusOK)
		want := pdf
		if method == http.MethodHead {
			want = nil
		}
		if !bytes.Equal(w.Body.Bytes(), want) || w.Header().Get("Content-Type") != "application/pdf" ||
			w.Header().Get("Content-Length") != strconv.Itoa(len(pdf)) ||
			w.Header().Get("Content-Security-Policy") != "sandbox" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s changed saved attachment representation: %v", method, w.Header())
		}
	}
	for _, tc := range []struct {
		path, token, detail string
		want                int
	}{
		{preview + "retained.pdf", "", "", http.StatusUnauthorized},
		{preview + "retained.pdf", member, "not the session owner or a workspace admin", http.StatusForbidden},
		{linkedPreview, owner, "runtime session not found", http.StatusNotFound},
		{preview + "missing.pdf", owner, "the attachment is gone", http.StatusNotFound},
		{preview + "alias.pdf", owner, "the attachment is gone", http.StatusNotFound},
		{preview + "hardlink.pdf", owner, "the attachment is gone", http.StatusNotFound},
		{preview + "wrong.pdf", owner, "the attachment is gone", http.StatusNotFound},
		{preview + "unreferenced.pdf", owner, "no such attachment", http.StatusNotFound},
		{preview + "%2E%2E%2Foutside.pdf", owner, "", http.StatusNotFound},
	} {
		w := call(t, router, http.MethodGet, tc.path, "", tc.token, nil)
		status(t, w, tc.want)
		if !strings.Contains(w.Body.String(), tc.detail) || bytes.Contains(w.Body.Bytes(), pdf) {
			t.Fatalf("%s changed the rejection or disclosed a file", tc.path)
		}
	}
	// A predecessor linked relative has no Go marker and is readable as dormant.
	if _, err := store.Writer.ExecContext(ctx, `DELETE FROM agent_runtime_entities
		WHERE session_id='active' AND kind='go_continuation' AND entity_id='control'`); err != nil {
		t.Fatal(err)
	}
	dormant := call(t, router, http.MethodGet, linkedPreview, "", owner, nil)
	status(t, dormant, http.StatusOK)
	if !bytes.Equal(dormant.Body.Bytes(), pdf) {
		t.Fatal("saved linked relative returned different bytes")
	}
	if after := snapshot(); after != before {
		t.Fatal("reading attachments changed compact saved history")
	}
	moved := filepath.Join(profile, "moved-runtime-attachments")
	if err := os.Rename(attachments, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, attachments); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, router, http.MethodGet, preview+"retained.pdf", "", owner, nil), http.StatusNotFound)
	if _, err := store.Writer.ExecContext(ctx, "DELETE FROM workspace_members WHERE workspace_id='shared' AND user_id='owner'"); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, router, http.MethodGet, preview+"retained.pdf", "", owner, nil), http.StatusForbidden)
	if mcpReleaseLedgerWitness(t, store.Reader) != ledger {
		t.Fatal("attachment reads changed the release ledger")
	}
}
