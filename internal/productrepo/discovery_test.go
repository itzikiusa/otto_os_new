package productrepo

import (
	"context"
	"errors"
	"otto/internal/core"
	"testing"
)

func TestSourceDiscoveryCreateGetListReportStatusRoundtrip(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	in := NewDiscoveryRun{StoryID: "s1", WorkspaceID: "w1", SwarmID: "sw1", ProjectID: "p1", BriefMD: "## Discovery Brief", CreatedBy: "u1"}
	run, e := r.CreateDiscoveryRun(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if run.Status != "running" {
		t.Fatal(run)
	}
	got, e := r.GetDiscoveryRunByProject(ctx, "p1")
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
	if got.ID != run.ID {
		t.Fatal(got)
	}
	in.ProjectID = "p2"
	in.BriefMD = "## Discovery Brief 2"
	run2, e := r.CreateDiscoveryRun(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	list, e := r.ListDiscoveryRunsForStory(ctx, "s1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 2 {
		t.Fatal(list)
	}
	if list[0].ID != run2.ID {
		t.Fatal(list)
	}
	if e = r.SetDiscoveryRunReport(ctx, run.ID, "## Findings"); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetDiscoveryRun(ctx, run.ID)
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
	if got.ReportMD == nil || *got.ReportMD != "## Findings" {
		t.Fatal(got)
	}
	if e = r.SetDiscoveryRunStatus(ctx, run.ID, "done"); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetDiscoveryRun(ctx, run.ID)
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
	if got.Status != "done" {
		t.Fatal(got)
	}
	var c core.Error
	if e = r.SetDiscoveryRunStatus(ctx, "nosuchid", "done"); !errors.As(e, &c) || c.Kind != core.NotFound {
		t.Fatal(e)
	}
	if e = r.SetDiscoveryRunReport(ctx, "nosuchid", "## nope"); !errors.As(e, &c) || c.Kind != core.NotFound {
		t.Fatal(e)
	}
}
func TestSourceRefinementThreadAndMessageRoundtrip(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	thread, e := r.CreateRefinementThread(ctx, NewRefinementThread{StoryID: "s1", WorkspaceID: "w1", CWD: "/tmp/refine/t1", Title: "Sharpen ACs", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	if thread.Status != "active" {
		t.Fatal(thread)
	}
	got, e := r.GetRefinementThread(ctx, thread.ID)
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
	if got.Title != "Sharpen ACs" {
		t.Fatal(got)
	}
	list, e := r.ListRefinementThreadsForStory(ctx, "s1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	a, e := r.CreateRefinementMessage(ctx, NewRefinementMessage{ThreadID: thread.ID, Role: "user", Body: "add edge cases"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreateRefinementMessage(ctx, NewRefinementMessage{ThreadID: thread.ID, Role: "agent", Body: "done", MetaJSON: ptr(`{"story_updated":true,"version_no":3}`)}); e != nil {
		t.Fatal(e)
	}
	msgs, e := r.ListRefinementMessages(ctx, thread.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(msgs) != 2 {
		t.Fatal(msgs)
	}
	if msgs[0].ID != a.ID {
		t.Fatal(msgs)
	}
	if msgs[0].Role != "user" {
		t.Fatal(msgs)
	}
	if e = r.ArchiveRefinementThread(ctx, thread.ID); e != nil {
		t.Fatal(e)
	}
	got, e = r.GetRefinementThread(ctx, thread.ID)
	if e != nil || got == nil {
		t.Fatal(got, e)
	}
	if got.Status != "archived" {
		t.Fatal(got)
	}
}
func TestSourceDiscoveryChatMessageRoundtrip(t *testing.T) {
	_, r := productFixture(t)
	ctx := context.Background()
	chat, e := r.CreateDiscoveryChat(ctx, NewDiscoveryChat{StoryID: "s1", WorkspaceID: "w1", CWD: "/tmp", Title: "Discovery", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	if chat.Status != "active" {
		t.Fatal(chat)
	}
	list, e := r.ListDiscoveryChatsForStory(ctx, "s1")
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 {
		t.Fatal(list)
	}
	if _, e = r.AddDiscoveryChatMessage(ctx, NewDiscoveryChatMessage{ChatID: chat.ID, Role: "user", Body: "help me scope X", MetaJSON: ptr(`{"ctx":"..."}`)}); e != nil {
		t.Fatal(e)
	}
	a, e := r.AddDiscoveryChatMessage(ctx, NewDiscoveryChatMessage{ChatID: chat.ID, Role: "agent", Body: "here's a plan", ActionsJSON: ptr(`[{"type":"add_questions"}]`)})
	if e != nil {
		t.Fatal(e)
	}
	if a.Role != "agent" {
		t.Fatal(a)
	}
	msgs, e := r.GetDiscoveryChatMessages(ctx, chat.ID)
	if e != nil {
		t.Fatal(e)
	}
	if len(msgs) != 2 {
		t.Fatal(msgs)
	}
	if msgs[0].Role != "user" {
		t.Fatal(msgs)
	}
	if msgs[1].ActionsJSON == nil {
		t.Fatal(msgs)
	}
	v, e := r.SetDiscoveryChatStatus(ctx, chat.ID, "archived")
	if e != nil {
		t.Fatal(e)
	}
	if v.Status != "archived" {
		t.Fatal(v)
	}
}
