package designhall

import (
	"context"
	"encoding/json"
	"otto/internal/settings"
	"testing"
)

func TestStoreUsesRealStoryWorkspaceLabelsAndOptInSettingsOnly(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	eq(t, s.Pool() == pool, true)
	label, e := s.StoryLabel(ctx, "missing")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, label, (*string)(nil))
	ws, e := s.StoryWorkspace(ctx, "missing")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, ws, (*string)(nil))
	execFixture(t, pool, `INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at)VALUES('story','real-workspace','jira','private-account','LOY-142','Rewards','https://example.invalid/story','u1',?,?)`, fixtureStamp, fixtureStamp)
	label, e = s.StoryLabel(ctx, "story")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, label, str("LOY-142 Rewards"))
	ws, e = s.StoryWorkspace(ctx, "story")
	if e != nil {
		t.Fatal(e)
	}
	eq(t, ws, str("real-workspace"))
	on, e := s.AutoTidy(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, on, false)
	if e = s.SetAutoTidy(ctx, true); e != nil {
		t.Fatal(e)
	}
	on, e = s.AutoTidy(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, on, true)
	if e = settings.New(pool).Put(ctx, "design.auto_tidy", json.RawMessage(`"true"`)); e != nil {
		t.Fatal(e)
	}
	on, e = s.AutoTidy(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, on, false)
}
