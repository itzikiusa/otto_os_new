package workflows

import (
	"context"
	"strings"
	"testing"
)

func TestWorkflowPublicationSourcePresenceAndAuthorityBeforeAnyRemote(t *testing.T) {
	t.Parallel()
	f := workflowActualPublicationFixture(t, "jira")
	ctx := context.Background()
	// Source p.get("story_id").or_else(input.get(...)) picks even null/wrong type.
	for _, value := range []any{nil, false, ""} {
		node := f.wf.Graph.Nodes[0]
		p := objectValue(node.Params)
		p.Set("story_id", value)
		node.Params = encodeRaw(p)
		if _, e := f.execute(ctx, node, encodeRaw(map[string]any{"story_id": f.story.ID})); e == nil || !strings.Contains(e.Error(), "missing story_id") {
			t.Fatal(value, e)
		}
	}
	node := f.wf.Graph.Nodes[0]
	p := objectValue(node.Params)
	p.Remove("story_id")
	node.Params = encodeRaw(p)
	if _, e := f.execute(ctx, node, encodeRaw(map[string]any{"story_id": f.story.ID})); e != nil {
		t.Fatal("absent source story parameter did not use input", e)
	}
	if _, e := f.store.db.Writer.Exec(`UPDATE workspace_members SET role='viewer' WHERE workspace_id='w' AND user_id='u'`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.execute(ctx, f.wf.Graph.Nodes[0], nil); e == nil {
		t.Fatal("viewer preview bypassed source Editor authority")
	}
	if _, e := f.store.db.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE workspace_id='w' AND user_id='u'`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.db.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at)VALUES('foreign','private-foreign','none','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.db.Writer.Exec(`UPDATE issue_accounts SET user_id='foreign' WHERE id=?`, f.account.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := f.execute(ctx, f.wf.Graph.Nodes[0], nil); e == nil {
		t.Fatal("foreign account owner preview was accepted")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 0 {
		t.Fatal("refused previews performed outbound action", f.requests)
	}
}
