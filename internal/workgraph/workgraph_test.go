package workgraph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T) (*Repo, *state.Store, *Service, *events.Subscription) {
	t.Helper()
	store, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "work.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	if e = store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w1','One','/fixture','2026-01-01T00:00:00+00:00'),('w2','Two','/fixture2','2026-01-01T00:00:00+00:00')")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	r := NewRepo(store)
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	return r, store, New(r, bus), sub
}
func ptr[T any](v T) *T { return &v }
func up(id string) WorkItemUpsert {
	return WorkItemUpsert{WorkspaceID: "w1", Kind: KindSession, SourceID: id, Title: "fix login", Goal: ptr("green"), Status: StatusRunning, Owner: ptr("u1"), OwnerKind: ActorUser, CostSoFar: ptr(1.5), RiskLevel: RiskMedium}
}
func mustItem(t *testing.T, r *Repo, u WorkItemUpsert) WorkItem {
	t.Helper()
	v, e := r.UpsertItem(context.Background(), u)
	if e != nil {
		t.Fatal(e)
	}
	return v.Item
}
func execSQL(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if e := s.WithWrite(context.Background(), func(tx *sql.Tx) error { _, e := tx.Exec(q, args...); return e }); e != nil {
		t.Fatal(e)
	}
}
func TestSourceEnumsStatusRiskAndWire(t *testing.T) {
	for _, k := range []WorkKind{KindSession, KindSwarm, KindGoalLoop, KindWorkflow, KindReview, KindProductStory, KindPR, KindExternalTrigger, KindOttoRun} {
		got, ok := ParseWorkKind(string(k))
		if !ok || got != k {
			t.Fatal(k)
		}
		b, e := json.Marshal(k)
		var decoded WorkKind
		if e != nil || json.Unmarshal(b, &decoded) != nil || decoded != k {
			t.Fatal(k, e)
		}
		if FromSource(k, "unknown") != StatusRunning {
			t.Fatal("fallback", k)
		}
	}
	for _, x := range []struct {
		k    WorkKind
		raw  string
		want WorkStatus
	}{{KindSession, "WORKING", StatusRunning}, {KindSession, "idle", StatusWaiting}, {KindSession, "reconnectable", StatusWaiting}, {KindSession, "archived", StatusDone}, {KindSwarm, "paused", StatusPending}, {KindSwarm, "active", StatusRunning}, {KindSwarm, "done", StatusSucceeded}, {KindSwarm, "aborted", StatusCancelled}, {KindGoalLoop, "blocked", StatusBlocked}, {KindGoalLoop, "exhausted", StatusFailed}, {KindWorkflow, "completed", StatusSucceeded}, {KindReview, "done", StatusSucceeded}, {KindPR, "merged", StatusDone}, {KindProductStory, "released", StatusDone}, {KindOttoRun, "awaiting_approval", StatusWaiting}, {KindOttoRun, "rejected", StatusCancelled}} {
		if got := FromSource(x.k, x.raw); got != x.want {
			t.Fatal(x, got)
		}
	}
	for _, k := range []WorkKind{KindWorkflow, KindProductStory} {
		if Risk(k, "ordinary") != RiskLow {
			t.Fatal(k)
		}
	}
	for _, k := range []WorkKind{KindSession, KindReview, KindSwarm, KindGoalLoop, KindPR, KindExternalTrigger, KindOttoRun} {
		if Risk(k, "ordinary") != RiskMedium {
			t.Fatal(k)
		}
	}
	for _, s := range []string{"security", "PAYMENT", "auth", "secret", "credential", "wallet", "compliance", "fraud", "prod", "production", "deploy", "migration"} {
		if Risk(KindWorkflow, s) != RiskHigh {
			t.Fatal(s)
		}
	}
	var invalid WorkKind
	if json.Unmarshal([]byte(`"SESSION"`), &invalid) == nil {
		t.Fatal("serde accepted invalid enum")
	}
	if LikeEscape(`a\b%_`) != `a\\b\%\_` {
		t.Fatal(LikeEscape(`a\b%_`))
	}
}
func TestSourceUpsertNoopHumanFieldsAndStrictDecoding(t *testing.T) {
	r, s, _, _ := fixture(t)
	ctx := context.Background()
	u := up("s1")
	first, e := r.UpsertItem(ctx, u)
	if e != nil || !first.Created || first.PrevStatus != nil {
		t.Fatal(first, e)
	}
	changed := u
	changed.Goal = ptr("ignored")
	changed.RiskLevel = RiskCritical
	changed.CostSoFar = nil
	if UpsertChanges(first.Item, changed) {
		t.Fatal("human fields caused rewrite")
	}
	execSQL(t, s, "UPDATE work_items SET updated_at='2020-01-01T00:00:00+00:00' WHERE id=?", first.Item.ID)
	next, e := r.UpsertItem(ctx, changed)
	if e != nil || next.Created || next.Item.UpdatedAt.RFC3339() != "2020-01-01T00:00:00+00:00" {
		t.Fatal(next, e)
	}
	changed.Status = StatusDone
	changed.Owner = nil
	changed.Branch = ptr("branch")
	v, e := r.UpsertItem(ctx, changed)
	if e != nil || v.Item.ID != first.Item.ID || v.PrevStatus == nil || *v.PrevStatus != StatusRunning || v.Item.Goal == nil || *v.Item.Goal != "green" || v.Item.RiskLevel != RiskMedium || v.Item.CostSoFar != 1.5 || v.Item.Owner != nil {
		t.Fatal(v, e)
	}
	v.Item, e = r.PatchItem(ctx, "w1", v.Item.ID, ptr(RiskCritical), ptr(""), nil)
	if e != nil || v.Item.Goal == nil || *v.Item.Goal != "" || v.Item.RiskLevel != RiskCritical {
		t.Fatal(v, e)
	}
	_, e = r.GetItem(ctx, "w2", first.Item.ID)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.NotFound {
		t.Fatal("cross-workspace", e)
	}
	execSQL(t, s, "UPDATE work_items SET created_at='2016-12-31T23:59:60Z' WHERE id=?", first.Item.ID)
	if _, e = r.GetItem(ctx, "w1", first.Item.ID); e != nil {
		t.Fatal("leap lost", e)
	}
	execSQL(t, s, "UPDATE work_items SET status='garbage' WHERE id=?", first.Item.ID)
	if _, e = r.GetItem(ctx, "w1", first.Item.ID); e == nil || !strings.Contains(e.Error(), "bad status value 'garbage'") {
		t.Fatal(e)
	}
}
func TestSourceLiteralSearchAndLimits(t *testing.T) {
	r, _, _, _ := fixture(t)
	for i, title := range []string{"50% done", "500 done", "a_b", `a\b`, "axb"} {
		u := up(fmt.Sprint(i))
		u.Title = title
		mustItem(t, r, u)
	}
	for _, q := range []string{"50%", "a_b", `a\b`} {
		v, e := r.ListItems(context.Background(), "w1", MissionFilter{Q: &q})
		if e != nil || len(v) != 1 {
			t.Fatal(q, v, e)
		}
	}
	v, e := r.ListItems(context.Background(), "w1", MissionFilter{Limit: ptr(int64(0))})
	if e != nil || len(v) != 1 {
		t.Fatal(v, e)
	}
}
func TestSourceApprovalEdgesArtifactsDetailSummaryGraph(t *testing.T) {
	r, _, _, _ := fixture(t)
	ctx := context.Background()
	one := mustItem(t, r, up("s1"))
	two := mustItem(t, r, up("s2"))
	edge, e := r.AddEdge(ctx, "w1", one.ID, two.ID, RelationReviews)
	if e != nil {
		t.Fatal(e)
	}
	again, e := r.AddEdge(ctx, "w1", one.ID, two.ID, RelationReviews)
	if e != nil || edge.ID != again.ID {
		t.Fatal(again, e)
	}
	event, e := r.AppendEvent(ctx, NewWorkEvent{WorkItemID: one.ID, WorkspaceID: "w1", Actor: ActorAgent, EventType: "tool_call", Payload: json.RawMessage(`{"tool":"grep"}`)})
	if e != nil || event.EventType != "tool_call" {
		t.Fatal(event, e)
	}
	for _, ref := range []*string{nil, ptr(""), ptr("repo:42")} {
		a := NewArtifact{WorkItemID: one.ID, WorkspaceID: "w1", Kind: ArtifactReport, Title: "verdict", Reference: ref, Payload: json.RawMessage(`{"verdict":"block"}`)}
		first, e := r.AddArtifact(ctx, a)
		if e != nil {
			t.Fatal(e)
		}
		a.Title = "changed"
		second, e := r.AddArtifact(ctx, a)
		if e != nil || first.ID != second.ID || second.Title != "verdict" {
			t.Fatal(second, e)
		}
		if yes, e := r.HasArtifact(ctx, one.ID, ArtifactReport, ref); e != nil || !yes {
			t.Fatal(yes, e)
		}
	}
	keys, e := r.ArtifactKeys(ctx, one.ID)
	if e != nil || len(keys) != 3 {
		t.Fatal(keys, e)
	}
	ap, e := r.RequestApproval(ctx, "w1", one.ID, ptr("ship?"), "u1")
	if e != nil || ap.Status != ApprovalPending {
		t.Fatal(ap, e)
	}
	detail, e := r.ItemDetail(ctx, "w1", one.ID)
	if e != nil || len(detail.Edges) != 1 || detail.Edges[0].Direction != "out" || detail.Edges[0].PeerID != two.ID || len(detail.Events) != 1 || len(detail.Artifacts) != 3 || !detail.NeedsApproval || detail.PendingApprovals != 1 {
		t.Fatal(detail, e)
	}
	data, e := json.Marshal(detail)
	var wire map[string]any
	if e != nil || json.Unmarshal(data, &wire) != nil || wire["id"] != one.ID || wire["item"] != nil || wire["goal"] != "green" {
		t.Fatal(string(data), e)
	}
	summary, e := r.Summary(ctx, "w1")
	if e != nil || summary.Total != 2 || summary.Active != 2 || summary.NeedsApproval != 1 || summary.TotalCost != 3 {
		t.Fatal(summary, e)
	}
	graph, e := r.Graph(ctx, "w1", MissionFilter{})
	if e != nil || len(graph.Nodes) != 2 || len(graph.Edges) != 1 {
		t.Fatal(graph, e)
	}
	decided, e := r.DecideApproval(ctx, "w1", ap.ID, ApprovalApproved, "u2", ptr("ok"))
	if e != nil || decided.Status != ApprovalApproved || decided.DecidedAt == nil {
		t.Fatal(decided, e)
	}
	_, e = r.DecideApproval(ctx, "w1", ap.ID, ApprovalRejected, "u2", nil)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.Conflict {
		t.Fatal(e)
	}
	summary, e = r.Summary(ctx, "w1")
	if e != nil || summary.NeedsApproval != 0 {
		t.Fatal(summary, e)
	}
	empty, e := r.Graph(ctx, "w2", MissionFilter{})
	if e != nil || empty.Nodes == nil || empty.Edges == nil || len(empty.Nodes) != 0 {
		t.Fatal(empty, e)
	}
}
func TestSourceServiceAuditAndEventBoundaries(t *testing.T) {
	r, _, svc, sub := fixture(t)
	ctx := context.Background()
	u := up("s1")
	item, created, e := svc.RecordCreated(ctx, u)
	if e != nil || !created {
		t.Fatal(item, created, e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal("no create event", e)
	}
	u.Title = "new title"
	u.CostSoFar = ptr(9.0)
	if _, e = svc.Record(ctx, u); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("no-op status broadcast", e)
	}
	u.Status = StatusDone
	if _, e = svc.Record(ctx, u); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal(e)
	}
	audits, e := r.EventsFor(ctx, item.ID, 50)
	if e != nil || len(audits) != 2 {
		t.Fatal(audits, e)
	}
	if e = svc.SetStatusBySession(ctx, "w1", "missing", "working"); e != nil {
		t.Fatal(e)
	}
	if e = svc.SetStatusBySession(ctx, "w1", "s1", "working"); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); e != nil {
		t.Fatal(e)
	}
	if e = svc.SetStatusBySession(ctx, "w1", "s1", "running"); e != nil {
		t.Fatal(e)
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal(e)
	}
	a := NewArtifact{WorkItemID: item.ID, WorkspaceID: "w1", Kind: ArtifactFile, Title: "file", Payload: json.RawMessage(`null`)}
	for range 2 {
		if _, e = svc.AddArtifact(ctx, a); e != nil {
			t.Fatal(e)
		}
	}
	audits, e = r.EventsFor(ctx, item.ID, 50)
	if e != nil || len(audits) != 5 {
		t.Fatal("source service repeats artifact audit", audits, e)
	}
	if _, e = sub.TryRecv(); !errors.Is(e, events.ErrEmpty) {
		t.Fatal("artifact unexpectedly broadcast", e)
	}
	if !reflect.DeepEqual(svc.Repo(), r) {
		t.Fatal("service repository duplicated")
	}
}
