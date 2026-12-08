package activityruntime

import (
	"context"
	"encoding/json"
	"otto/internal/activitymodel"
	"otto/internal/activityrepo"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"testing"
)

func TestActivityServiceRequiresSelectedConcreteOwners(t *testing.T) {
	svc, _ := activityServiceFixture(t)
	base := ServiceOptions{Lifecycle: context.Background(), Store: svc.store, Manager: svc.manager, Events: svc.events, ProofGate: svc.proofGate, Notifications: svc.notifications}
	for name, mutate := range map[string]func(*ServiceOptions){"nil-manager": func(o *ServiceOptions) { o.Manager = nil }, "zero-manager": func(o *ServiceOptions) { o.Manager = &sessionmanager.Manager{} }, "no-lifetime": func(o *ServiceOptions) { o.Lifecycle = nil }, "no-proof": func(o *ServiceOptions) { o.ProofGate = nil }, "no-notifications": func(o *ServiceOptions) { o.Notifications = nil }, "no-bus": func(o *ServiceOptions) { o.Events = nil }} {
		o := base
		mutate(&o)
		if p, e := NewService(o); e == nil {
			if p != nil {
				p.Close(context.Background())
			}
			t.Fatalf("%s accepted", name)
		}
	}
	other, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	bad := base
	bad.Events = other
	if _, e = NewService(bad); e == nil {
		t.Fatal("foreignBus accepted")
	}
	repo, e := notifications.New(svc.store)
	if e != nil {
		t.Fatal(e)
	}
	foreign, e := notifications.NewService(repo, other)
	if e != nil {
		t.Fatal(e)
	}
	bad = base
	bad.Notifications = foreign
	if _, e = NewService(bad); e == nil {
		t.Fatal("sameStore foreignnoticeBus accepted")
	}
	if !svc.manager.UsesStore(svc.store) || !svc.manager.UsesEvents(svc.events) || svc.manager.UsesEvents(other) {
		t.Fatal("immutable manager identities")
	}
}
func TestActivityServiceRealPendingTasksInvalidIngestAndBorrowedClose(t *testing.T) {
	svc, session := activityServiceFixture(t)
	ctx := context.Background()
	rows, e := svc.ReplaceTasks(ctx, session, []activityrepo.NewTask{{Title: "pending realtask", Status: activitymodel.TaskStatusPending}})
	if e != nil || len(rows) != 1 || rows[0].Title != "pending realtask" {
		t.Fatal(rows, e)
	}
	var packs int
	if e = svc.store.Reader.QueryRow(`SELECT count(*) FROM proof_packs`).Scan(&packs); e != nil || packs != 0 {
		t.Fatal("noncompletion queuedproof", packs, e)
	}
	svc.IngestClaude(ctx, session.ID, "not-an-actual-manager-token", normalizerValue(t, `{"hook_event_name":"Stop"}`))
	svc.IngestCodex(ctx, session.ID, "", normalizerValue(t, `{"type":"agent-turn-complete"}`))
	trail, e := svc.repo.ListTrail(ctx, session.ID, 500)
	if e != nil || len(trail) != 0 {
		t.Fatal("invalidtoken sideeffect", trail, e)
	}
	if e = svc.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.ReplaceTasks(ctx, session, nil); e == nil {
		t.Fatal("closedserviceadmitted")
	}
	rows, e = svc.repo.ListTasks(ctx, session.ID)
	if e != nil || len(rows) != 1 {
		t.Fatal("borrowedrepo closed/mutated", rows, e)
	}
	if !svc.proofGate.Available() {
		t.Fatal("service closedborrowedProofGate")
	}
	if _, e = svc.notifications.Repo().GetSettings(ctx); e != nil {
		t.Fatal("borrowednotificationsclosed", e)
	}
}
func TestActivitySourceMonitorAndASCIIQuirks(t *testing.T) {
	s := sessionmodel.Session{Kind: sessionmodel.Agent, Provider: "codex"}
	for _, source := range noticeBackgroundSources {
		b, _ := json.Marshal(map[string]string{"source": source})
		s.Meta = b
		if attentionWanted(s) {
			t.Fatal("source monitorbackground notquiet", source)
		}
	}
	for _, source := range []string{"goal_loop", "review_summarizer", "scheduled_task", "design_assist"} {
		b, _ := json.Marshal(map[string]string{"source": source})
		s.Meta = b
		if !attentionWanted(s) {
			t.Fatal("sidebar list incorrectly substituted forsource monitor", source)
		}
	}
	if !containsWaitingInputASCII("Claude is WAITING FOR YOUR INPUT") || containsWaitingInputASCII("Claude is waİting for your input") {
		t.Fatal("sourceASCII-only suppression")
	}
}
