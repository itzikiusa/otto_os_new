package agentpolicy

import (
	"context"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func stateFixture(t *testing.T) (*state.Store, *Service) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, sql := range []string{
		`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('user','user','synthetic','User',0,'2026-01-01T00:00:00Z')`,
		`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture','/outside','2026-01-01T00:00:00Z')`,
		`INSERT INTO personal_agents(id,workspace_id,name,created_at,updated_at) VALUES('personal','ws','Fixture','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
	} {
		if _, err = store.Writer.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	bus, err := events.NewBus(16)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	service, err := New(Options{Store: store, Events: bus, BootID: "fixture-epoch"})
	if err != nil {
		t.Fatal(err)
	}
	return store, service
}
func insertSession(t *testing.T, store *state.Store, id, meta string) {
	t.Helper()
	if _, err := store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES(?,'ws','agent','shell','Fixture','idle','/outside','user','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z',?)`, id, meta); err != nil {
		t.Fatal(err)
	}
}
func TestSourceStateBindingMissingFailsClosedForMutationsAndDoesNotCacheMiss(t *testing.T) {
	store, service := stateFixture(t)
	ctx := context.Background()
	sid := "missing"
	credential := auth.Context{ManagedSessionID: &sid}
	gate, agent := service.Evaluate(ctx, credential, "create_pr", map[string]any{}, nil)
	if gate.Kind != Deny || agent != nil {
		t.Fatal(gate, agent)
	}
	if gate, _ = service.Evaluate(ctx, credential, "get_pr", map[string]any{}, nil); gate.Kind != Pass {
		t.Fatal(gate)
	}
	insertSession(t, store, sid, `{"read_only":false}`)
	if gate, _ = service.Evaluate(ctx, credential, "create_pr", map[string]any{}, nil); gate.Kind != Pass {
		t.Fatal("missing binding cached", gate)
	}
	readonly := "readonly"
	insertSession(t, store, readonly, `{"read_only":true}`)
	credential.MCPSessionID = &readonly
	if gate, _ = service.Evaluate(ctx, credential, "create_pr", map[string]any{}, nil); gate.Kind != Deny {
		t.Fatal("source MCP binding precedence lost", gate)
	}
	spoof := sessionmodel.Session{ID: "different", WorkspaceID: "ws", Meta: []byte(`{"read_only":false}`)}
	if gate, _ = service.Evaluate(ctx, credential, "create_pr", map[string]any{}, &spoof); gate.Kind != Deny {
		t.Fatal("wrong preloaded session trusted", gate)
	}
	if _, err := store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":false}' WHERE id='readonly'`); err != nil {
		t.Fatal(err)
	}
	if binding := service.SessionBinding(ctx, readonly); binding == nil || !binding.ReadOnly {
		t.Fatal("source immutable binding cache not retained")
	}
}
func TestSourceAutonomyStateRulesInvalidationAndUnattendedException(t *testing.T) {
	store, service := stateFixture(t)
	ctx := context.Background()
	sid := "agent"
	insertSession(t, store, sid, `{"personal_agent":"personal","source":"workflow"}`)
	credential := auth.Context{ManagedSessionID: &sid}
	if _, err := store.Writer.Exec(`INSERT INTO personal_agent_autonomy(agent_id,config_json,updated_at) VALUES('personal','{"rules":[{"text":"Ask before touching production","enforce":{"kind":"approval","terms":["prod"]}}]}','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	gate, agent := service.Evaluate(ctx, credential, "k8s_action", value(t, `{"cluster":"prod-eu"}`), nil)
	if gate.Kind != ForceApproval || gate.Risk != "agent_rule" || agent == nil || agent.AgentID != "personal" || agent.SessionID != sid || agent.WorkspaceID != "ws" {
		t.Fatal(gate, agent)
	}
	if _, err := store.Writer.Exec(`UPDATE personal_agent_autonomy SET config_json='{"proactive":null,"rules":[{"enforce":{"kind":"deny","terms":["prod"]}}]}' WHERE agent_id='personal'`); err != nil {
		t.Fatal(err)
	}
	service.InvalidateAutonomy("personal")
	if gate, _ = service.Evaluate(ctx, credential, "k8s_action", value(t, `{"cluster":"prod"}`), nil); gate.Kind != Pass {
		t.Fatal("invalid full autonomy did not fall back as source", gate)
	}
	if gate, _ = service.Evaluate(ctx, credential, "test_integration", map[string]any{}, nil); gate.Kind != ForceApproval {
		t.Fatal("personal agent exempted from sensitive gate", gate)
	}
	unattended := "scheduled"
	insertSession(t, store, unattended, `{"source":"scheduled_task"}`)
	credential.ManagedSessionID = &unattended
	if gate, _ = service.Evaluate(ctx, credential, "test_integration", map[string]any{}, nil); gate.Kind != Pass {
		t.Fatal("configured unattended automation parked on sensitive gate", gate)
	}
	if len(service.Activity().Recent("personal", 10)) != 3 {
		t.Fatal("actual personal activity missing")
	}
}
func TestSourceActivityRingEventsCursorsAndWaitingDeduplication(t *testing.T) {
	_, service := stateFixture(t)
	activity := service.Activity()
	subscription := service.options.Events.Subscribe()
	defer subscription.Close()
	for i := 0; i < 205; i++ {
		activity.RecordToolCall("ws", "personal", "session", "get_pr", Gate{Kind: Pass})
	}
	recent := activity.Recent("personal", 210)
	if len(recent) != 200 || recent[0].Seq <= recent[1].Seq {
		t.Fatal(len(recent))
	}
	newer := activity.RecentAfter("personal", recent[2].Seq, 10)
	if len(newer) != 2 {
		t.Fatal(len(newer))
	}
	if !activity.CursorIsCurrent(activity.LastSeq(), nil) || activity.CursorIsCurrent(activity.LastSeq()+1, nil) {
		t.Fatal("cursor generation bound lost")
	}
	old := "previous-epoch"
	if activity.CursorIsCurrent(0, &old) {
		t.Fatal("old boot accepted")
	}
	sid := "session"
	activity.RecordApprovalWaiting("ws", "personal", &sid, "create_pr", "approval")
	activity.RecordApprovalWaiting("ws", "personal", &sid, "create_pr", "approval")
	if ids := activity.WaitingApprovalIDs("personal"); len(ids) != 1 || ids[0] != "approval" {
		t.Fatal(ids)
	}
	// Use a fresh subscription to inspect the actual source event variant.
	sub := service.options.Events.Subscribe()
	defer sub.Close()
	activity.RecordToolCall("ws", "personal", sid, "get_pr", Gate{Kind: Pass})
	event, err := sub.TryRecv()
	if err != nil {
		t.Fatal(err)
	}
	actual, ok := event.(events.PersonalAgentActivity)
	if !ok || actual.WorkspaceID != "ws" || actual.AgentID != "personal" || actual.Kind != "tool_call" {
		t.Fatal(event)
	}
	activity.Clear("personal")
	if got := activity.Recent("personal", 10); len(got) != 0 {
		t.Fatal(got)
	}
}
