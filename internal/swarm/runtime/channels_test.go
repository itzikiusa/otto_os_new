package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/channels"
	"otto/internal/identity"
	"otto/internal/orchestrator"
	"otto/internal/swarmrepo"
)

func channelHost(t *testing.T) (*Host, HostOptions, MetaTurnRequest) {
	t.Helper()
	o, _ := hostFixture(t)
	req := metaRequest(t, o)
	// A genuinely closed runner fences the real planner fallback; no fake LLM
	// callback and no generated/installed provider can execute in this fixture.
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(o.Home, "absent-channel-planner"), Home: o.Home, Lifecycle: context.Background(), Env: [][2]string{{"HOME", o.Home}, {"PATH", ""}}})
	if e != nil {
		t.Fatal(e)
	}
	runner.Close()
	o.Orchestrator = orchestrator.NewOrchestrator(runner)
	h, e := NewHost(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	return h, o, req
}
func TestChannelKeywordSourceUnicodeBoundaries(t *testing.T) {
	for _, c := range []struct {
		text, key, want string
		ok              bool
	}{
		{"  Deploy the app", "deploy", " the app", true}, {"deploy", "DEPLOY", "", true},
		{"dep", "deploy", "", false}, {"ship it", "deploy", "", false},
		{"K8s rollout", "k8s", " rollout", true}, {"Ünïcode go", "ünïcode", " go", true},
		// Rust lowercases each scalar independently, without contextual final sigma.
		{"ΟΣ go", "οσ", " go", true},
	} {
		got, ok := stripKeyword(c.text, c.key)
		if got != c.want || ok != c.ok {
			t.Fatalf("%q/%q = %q,%v want %q,%v", c.text, c.key, got, ok, c.want, c.ok)
		}
	}
}
func TestLaunchChannelPersistsExplicitGoalsOriginAndJoinsPlanner(t *testing.T) {
	h, o, req := channelHost(t)
	row, e := o.Repository.GetSwarm(context.Background(), req.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	no := false
	zero := int64(0)
	thread := "private-thread"
	id, e := h.Launch(context.Background(), row, LaunchOpts{Goal: strings.Repeat("界", 90) + "\r\nsecond", CreatedBy: req.User.ID, Origin: &Origin{Channel: "slack", Chat: "private-chat", Thread: &thread}, Goals: []GoalSpec{{Title: "  "}, {Title: "real-goal", MaxRetries: &zero, Blocking: &no}}, Start: false})
	if e != nil {
		t.Fatal(e)
	}
	if e = h.CloseContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	p, e := o.Repository.GetProject(context.Background(), id)
	if e != nil || p.Name != strings.Repeat("界", 80) || p.OriginChannel == nil || *p.OriginChannel != "slack" || p.OriginThread == nil || *p.OriginThread != thread {
		t.Fatal(p, e)
	}
	goals, e := o.Repository.ListGoalsForProject(context.Background(), id)
	if e != nil || len(goals) != 1 || goals[0].OrderIdx != 1 || goals[0].MaxRetries != 0 || goals[0].Blocking || goals[0].CreatedBy != req.User.ID {
		t.Fatal(goals, e)
	}
	tasks, e := o.Repository.ListTasks(context.Background(), id)
	if e != nil || len(tasks) != 0 {
		t.Fatal("closed actual planner fabricated tasks", tasks, e)
	}
	if _, e = h.Launch(context.Background(), row, LaunchOpts{Goal: "closed", CreatedBy: req.User.ID}); e == nil {
		t.Fatal("closed host admitted launch")
	}
}
func TestChannelTriggerUsesConfiguredActorAndExactChatKeyword(t *testing.T) {
	h, o, req := channelHost(t)
	ctx := context.Background()
	actor, e := identity.New(o.Store).Create(ctx, "private-trigger-owner", "fixture", "Trigger owner", true)
	if e != nil {
		t.Fatal(e)
	}
	_, e = o.Repository.CreateTrigger(ctx, swarmrepo.NewTrigger{SwarmID: req.SwarmID, WorkspaceID: req.Workspace.ID, Channel: "slack", MatchChat: " private-chat ", Keyword: "k8s", Reply: true, Enabled: true, CreatedBy: actor.ID})
	if e != nil {
		t.Fatal(e)
	}
	trigger := NewChannelTrigger(h)
	input := channels.ChannelTriggerInput{WorkspaceID: req.Workspace.ID, Channel: "slack", Chat: "other", User: "untrusted-channel-user", Text: "K8s rollout"}
	if ack := trigger.TryLaunch(ctx, input); ack != nil {
		t.Fatal(ack)
	}
	input.Chat = "private-chat"
	input.Text = "k8s  "
	if ack := trigger.TryLaunch(ctx, input); ack != nil {
		t.Fatal("empty goal launched", ack)
	}
	input.Text = "K8s rollout"
	ack := trigger.TryLaunch(ctx, input)
	if ack == nil || ack.Reply != "🐝 Launched **meta** on: _rollout_ — I'll report back here." {
		t.Fatal(ack)
	}
	if e = h.CloseContext(ctx); e != nil {
		t.Fatal(e)
	}
	projects, e := o.Repository.ListProjects(ctx, req.SwarmID)
	if e != nil || len(projects) != 1 || projects[0].CreatedBy != actor.ID || projects[0].OriginChat == nil || *projects[0].OriginChat != "private-chat" {
		t.Fatal(projects, e)
	}
}
