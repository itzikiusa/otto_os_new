package product

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
	"time"
)

func TestSessionContextInjectRequestPreservesSourceDefaultsAndModel(t *testing.T) {
	story := productrepo.ProductStory{SourceKey: "JIRA-42", CWD: ptr("/raw/story/../path")}
	req := injectSessionCreateRequest(story, "codex", "/raw/temp/../dir", InjectSessionRequest{Model: ptr("  fast\n")})
	if req.Kind != sessionmodel.Agent || req.Model != nil || *req.Title != "Implement JIRA-42" || *req.Provider != "codex" || *req.CWD != *story.CWD || string(req.Meta) != `{"model":"fast"}` {
		t.Fatal(req, string(req.Meta))
	}
	req = injectSessionCreateRequest(story, "codex", "/temp", InjectSessionRequest{Provider: ptr(""), CWD: ptr(""), Model: ptr(" \n")})
	if *req.Provider != "" || *req.CWD != "" || len(req.Meta) != 0 {
		t.Fatal("presentempty source options lost", req)
	}
	story.CWD = nil
	req = injectSessionCreateRequest(story, "claude", "", InjectSessionRequest{})
	if *req.CWD != "" {
		t.Fatal("source empty standard temp normalized", req)
	}
}

func TestSessionContextAttachRealMetaAndJoinedDelayedOwner(t *testing.T) {
	o, r, l, ws, story := privateLauncher(t)
	ctx := context.Background()
	user := identity.User{ID: "owner"}
	row, err := sessionsrepo.New(o.Store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: user.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Owned", CWD: ws.RootPath, Meta: json.RawMessage(`{"keep":"original"}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.New(o.Store).Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := l.AttachProduct(ctx, user, row.ID, story.ID, token)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]json.RawMessage
	if err = json.Unmarshal(updated.Meta, &meta); err != nil || string(meta["keep"]) != `"original"` || !strings.Contains(string(meta["product_story"]), story.ID) {
		t.Fatal(string(updated.Meta), err)
	}
	r.tasks.mu.Lock()
	active := r.tasks.active
	r.tasks.mu.Unlock()
	if active == 0 {
		t.Fatal("source delayed input detached from owned runtime")
	}
	deadline, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if err = r.Close(deadline); err != nil {
		t.Fatal("delay did not cancel/join", err)
	}
	r.tasks.mu.Lock()
	active = r.tasks.active
	r.tasks.mu.Unlock()
	if active != 0 {
		t.Fatal("delayed task not joined")
	}
	if _, err = l.AttachProduct(ctx, user, row.ID, story.ID, token); err == nil || !strings.Contains(err.Error(), "closing") {
		t.Fatal("postClose accepted", err)
	}
	if _, err = o.Repository.GetStory(ctx, story.ID); err != nil {
		t.Fatal("closed borrowedStore", err)
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("metadata attach spawned provider")
	}
}

func TestSessionContextAttachSourceOrderingAndQueuedFailure(t *testing.T) {
	o, r, l, ws, story := privateLauncher(t)
	ctx := context.Background()
	user := identity.User{ID: "owner"}
	row, err := sessionsrepo.New(o.Store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: user.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Owned", CWD: ws.RootPath, Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.New(o.Store).Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l.AttachProduct(ctx, identity.User{ID: "stranger"}, row.ID, "missing", token); err == nil || !strings.Contains(err.Error(), "not a member") {
		t.Fatal("workspace role before story lookup", err)
	}
	peer, err := identity.New(o.Store).Create(ctx, "context-peer", "fixture", "Peer", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'editor')`, ws.ID, peer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = l.AttachProduct(ctx, peer, row.ID, "missing", token); err == nil || !strings.Contains(err.Error(), "not the session owner") {
		t.Fatal("owner boundary before story lookup", err)
	}
	foreign, err := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Elsewhere", CreatedBy: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l.AttachProduct(ctx, user, row.ID, foreign.ID, token); err == nil || !strings.Contains(err.Error(), "story not found in workspace") {
		t.Fatal(err)
	}
	if _, err = o.Store.Writer.Exec(`CREATE TRIGGER block_context_meta BEFORE UPDATE OF meta_json ON sessions BEGIN SELECT RAISE(ABORT,'fixture metadata rejection');END`); err != nil {
		t.Fatal(err)
	}
	if _, err = l.AttachProduct(ctx, user, row.ID, story.ID, token); err == nil {
		t.Fatal("metadata write failure hidden")
	}
	r.tasks.mu.Lock()
	active := r.tasks.active
	r.tasks.mu.Unlock()
	if active == 0 {
		t.Fatal("source queues input before metadata update")
	}
	if err = r.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSessionContextCapturedTempCopyAndQueuedSetupClose(t *testing.T) {
	o, r, l, ws, story := privateLauncher(t)
	ctx := context.Background()
	raw := "/raw/alias/../standard"
	options := l.options
	options.SessionTempDir = &raw
	captured, err := NewLauncher(options)
	if err != nil {
		t.Fatal(err)
	}
	raw = "changed"
	if captured.options.SessionTempDir == nil || *captured.options.SessionTempDir != "/raw/alias/../standard" {
		t.Fatal("captured rawtemp mutated")
	}
	user := identity.User{ID: "owner"}
	row, err := sessionsrepo.New(o.Store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: user.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Queued", CWD: ws.RootPath, Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.New(o.Store).Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	o.Store.Writer.SetMaxOpenConns(1)
	lease, err := o.Store.Writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	baseline := o.Store.Writer.Stats().WaitCount
	result := make(chan error, 1)
	go func() { _, err := captured.AttachProduct(ctx, user, row.ID, story.ID, token); result <- err }()
	deadline := time.After(time.Second)
	for o.Store.Writer.Stats().WaitCount == baseline {
		select {
		case err := <-result:
			t.Fatal("did not queue actual writer", err)
		case <-deadline:
			t.Fatal("setup never queued writer")
		case <-time.After(time.Millisecond):
		}
	}
	closeCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if err = r.Close(closeCtx); err != nil {
		t.Fatal("blocked setup not canceled/joined", err)
	}
	select {
	case err = <-result:
		if err == nil {
			t.Fatal("queued write succeeded with held lease")
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("admitted setup did not return after joined close")
	}
}
