package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/apiclient"
	"otto/internal/automation"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/personalagentsrepo"
	"otto/internal/review"
	"otto/internal/runwithottorepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"reflect"
	"strings"
	"testing"
	"time"
)

type bootRecoveryRows struct{ run, session, review, personal, api, goal, swarm, scheduled, workflow string }

func bootRecoveryMust(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func bootRecoveryQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

// Seed concrete repositories, never a fake recovery callback. Only disabled
// personal agents/tasks and transform-only workflows are created. The dormant
// connection session has no holder/provider conversation and cannot spawn CLI.
func seedBootRecoveryRows(t *testing.T, db *state.Store, ws, user string, terminal bool) bootRecoveryRows {
	t.Helper()
	ctx := context.Background()
	out := bootRecoveryRows{}
	rr := runwithottorepo.NewRepository(db)
	run, e := rr.Create(ctx, runwithottorepo.NewRun{WorkspaceID: ws, Title: "private recovery", SourceKind: runwithottorepo.SourceChannel, SourceRef: "private-thread", Mode: runwithottorepo.SingleAgent, OriginKind: runwithottorepo.OriginUI, CreatedBy: user})
	bootRecoveryMust(t, e)
	out.run = run.ID
	rs := runwithottorepo.StatusExecuting
	if terminal {
		rs = runwithottorepo.StatusCompleted
	}
	bootRecoveryMust(t, rr.SetStatus(ctx, run.ID, rs))
	rv := review.NewRepository(db)
	oldReview, e := rv.CreateReview(ctx, "private-unexecuted-repo", 1)
	bootRecoveryMust(t, e)
	out.review = oldReview.ID
	agents := []review.AgentState{{Name: "private reviewer", Provider: "claude", Status: "running"}, {Name: "summary", Provider: "claude", Status: "pending"}}
	if terminal {
		for i := range agents {
			agents[i].Status = "done"
		}
		bootRecoveryMust(t, rv.SetStatus(ctx, oldReview.ID, review.ReviewDone, nil))
	}
	bootRecoveryMust(t, rv.SetAgents(ctx, oldReview.ID, agents))
	pa := personalagentsrepo.New(db)
	input := personalagentsrepo.NewPersonalAgentDefaults(ws, "private disabled recovery")
	input.Enabled = false
	input.CreatedBy = &user
	agent, e := pa.Create(ctx, input)
	bootRecoveryMust(t, e)
	personal, e := pa.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: ws, Trigger: "manual"})
	bootRecoveryMust(t, e)
	out.personal = personal.ID
	if terminal {
		bootRecoveryMust(t, pa.FinishRun(ctx, personal.ID, personalagentsrepo.FinishAgentRun{Status: "ok", Summary: "retained"}))
	}
	out.api = core.NewID()
	as := "running"
	if terminal {
		as = "completed"
	}
	bootRecoveryMust(t, apiclient.NewRepository(db).SaveRunHeader(ctx, apiclient.AutomationRun{ID: out.api, WorkspaceID: ws, AutomationID: "private-automation", CreatedBy: user, Status: as, CreatedAt: chronotime.Now().RFC3339(), ResultRows: []uint64{}, ResultIDs: []string{}}))
	gr := automation.NewGoalLoopsRepo(db)
	goal, e := gr.Create(ctx, automation.NewGoalLoop{WorkspaceID: ws, Name: "private recovery goal", RepoPath: t.TempDir(), CreatedBy: user, Definition: automation.GoalLoopDefinition{Title: "private"}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig()})
	bootRecoveryMust(t, e)
	out.goal = goal.ID
	if terminal {
		bootRecoveryMust(t, gr.Finalize(ctx, goal.ID, automation.GoalStopped, nil, nil))
	} else {
		_, e = gr.MarkRunning(ctx, goal.ID, chronotime.Now())
		bootRecoveryMust(t, e)
	}
	sw := swarmrepo.New(db)
	swarm, e := sw.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: ws, Name: "private paused swarm", Config: json.RawMessage(`{}`), CreatedBy: user})
	bootRecoveryMust(t, e)
	sr, e := sw.CreateRun(ctx, swarmrepo.NewRun{SwarmID: swarm.ID, WorkspaceID: ws, AgentID: core.NewID(), Kind: "task", Trigger: "coordinator"})
	bootRecoveryMust(t, e)
	out.swarm = sr.ID
	if terminal {
		done := "done"
		_, e = sw.UpdateRun(ctx, sr.ID, swarmrepo.RunPatch{Status: &done})
		bootRecoveryMust(t, e)
	}
	st := automation.NewScheduledTasksRepo(db)
	task := automation.DefaultScheduledTask(ws, "private disabled task")
	task.Enabled = false
	task.CreatedBy = &user
	saved, e := st.Create(ctx, task)
	bootRecoveryMust(t, e)
	scheduled, e := st.CreateRun(ctx, automation.NewRun{TaskID: saved.ID, WorkspaceID: ws, Trigger: "manual"})
	bootRecoveryMust(t, e)
	out.scheduled = scheduled.ID
	if terminal {
		bootRecoveryMust(t, st.FinishRun(ctx, scheduled.ID, automation.FinishRun{Status: "ok", Summary: "retained"}))
	}
	wf := workflows.NewStore(db)
	definition, e := wf.Create(ctx, ws, "private recovery transform", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "private-transform", Kind: "transform", Params: json.RawMessage(`{"json":{"private_recovery":true}}`)}}}, user)
	bootRecoveryMust(t, e)
	child, e := wf.CreateRun(ctx, definition.ID, ws, json.RawMessage(`{}`), &user)
	bootRecoveryMust(t, e)
	out.workflow = child.ID
	if terminal {
		_, e = wf.UpdateRun(ctx, child.ID, workflows.RunSuccess, []workflows.NodeRunState{}, nil, true)
		bootRecoveryMust(t, e)
	}
	return out
}
func bootRecoveryStatuses(t *testing.T, db *state.Store, r bootRecoveryRows) []string {
	t.Helper()
	out := []string{}
	for _, p := range [][2]string{{"otto_runs", r.run}, {"pr_reviews", r.review}, {"personal_agent_runs", r.personal}, {"api_automation_runs", r.api}, {"goal_loops", r.goal}, {"swarm_runs", r.swarm}, {"scheduled_task_runs", r.scheduled}, {"workflow_runs", r.workflow}} {
		var s string
		bootRecoveryMust(t, db.Reader.QueryRow("SELECT status FROM "+p[0]+" WHERE id=?", p[1]).Scan(&s))
		out = append(out, s)
	}
	return out
}
func bootRecoveryJournal(t *testing.T, db *state.Store) []string {
	t.Helper()
	rows, e := db.Reader.Query("SELECT phase FROM private_boot_recovery_journal ORDER BY seq")
	bootRecoveryMust(t, e)
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		bootRecoveryMust(t, rows.Scan(&s))
		out = append(out, s)
	}
	bootRecoveryMust(t, rows.Err())
	return out
}
func installBootRecoveryJournal(t *testing.T, db *state.Store, r bootRecoveryRows) {
	t.Helper()
	_, e := db.Writer.Exec("CREATE TABLE private_boot_recovery_journal(seq INTEGER PRIMARY KEY AUTOINCREMENT,phase TEXT NOT NULL)")
	bootRecoveryMust(t, e)
	// Literal fixture-owned identifiers only; all generated row values quoted.
	for i, p := range [][4]string{{"otto_runs", r.run, "run", "failed"}, {"sessions", r.session, "manager", "reconnectable"}, {"pr_reviews", r.review, "review", "error"}, {"personal_agent_runs", r.personal, "personal", "error"}, {"api_automation_runs", r.api, "api", "interrupted"}, {"goal_loops", r.goal, "goal", "paused"}, {"swarm_runs", r.swarm, "swarm", "stopped"}, {"scheduled_task_runs", r.scheduled, "scheduled", "error"}, {"workflow_runs", r.workflow, "workflow", "running"}} {
		q := fmt.Sprintf("CREATE TRIGGER private_boot_record_%d AFTER UPDATE OF status ON %s WHEN NEW.id=%s AND NEW.status=%s AND OLD.status!=NEW.status BEGIN INSERT INTO private_boot_recovery_journal(phase)VALUES(%s);END", i, p[0], bootRecoveryQuote(p[1]), bootRecoveryQuote(p[3]), bootRecoveryQuote(p[2]))
		_, e = db.Writer.Exec(q)
		bootRecoveryMust(t, e)
	}
	_, e = db.Writer.Exec("CREATE TRIGGER private_boot_manager_barrier BEFORE UPDATE OF status ON sessions WHEN NEW.id=" + bootRecoveryQuote(r.session) + " AND NEW.status='reconnectable' BEGIN SELECT CASE WHEN(SELECT status FROM otto_runs WHERE id=" + bootRecoveryQuote(r.run) + ")!='failed' THEN RAISE(ABORT,'source Run recovery must precede Manager restore') END;END")
	bootRecoveryMust(t, e)
	// Actual workflow driver writes running only after every old-life producer
	// was settled. This is a real SQLite barrier, not an injected ready callback.
	predicates := []string{}
	for _, p := range [][3]string{{"otto_runs", r.run, "failed"}, {"pr_reviews", r.review, "error"}, {"personal_agent_runs", r.personal, "error"}, {"api_automation_runs", r.api, "interrupted"}, {"goal_loops", r.goal, "paused"}, {"swarm_runs", r.swarm, "stopped"}, {"scheduled_task_runs", r.scheduled, "error"}} {
		predicates = append(predicates, "(SELECT status FROM "+p[0]+" WHERE id="+bootRecoveryQuote(p[1])+")!="+bootRecoveryQuote(p[2]))
	}
	predicates = append(predicates, "EXISTS(SELECT 1 FROM pr_reviews,json_each(agents_json) a WHERE pr_reviews.id="+bootRecoveryQuote(r.review)+" AND json_extract(a.value,'$.status') IN('pending','running','waiting'))")
	_, e = db.Writer.Exec("CREATE TRIGGER private_boot_workflow_barrier BEFORE UPDATE OF status ON workflow_runs WHEN NEW.id=" + bootRecoveryQuote(r.workflow) + " AND NEW.status='running' BEGIN SELECT CASE WHEN " + strings.Join(predicates, " OR ") + " THEN RAISE(ABORT,'source global old-life recovery incomplete before workflow driver') END;END")
	bootRecoveryMust(t, e)
}

func TestSourceGlobalRecoveryBarrierAndNoSecondStartReap(t *testing.T) {
	ctx := context.Background()
	var old, terminal bootRecoveryRows
	var wid, uid string
	f := integrated(t, func(db *state.Store, _ *BootOptions) {
		u, _ := seedAccount(t, &bootFixture{store: db}, "private-global-recovery", true)
		uid = u.ID
		ws, e := workspaces.New(db).Create(ctx, "private global recovery", t.TempDir(), u.ID)
		bootRecoveryMust(t, e)
		wid = ws.ID
		old = seedBootRecoveryRows(t, db, wid, uid, false)
		terminal = seedBootRecoveryRows(t, db, wid, uid, true)
		session, e := sessionsrepo.New(db).Create(ctx, sessionsrepo.NewSession{WorkspaceID: wid, Kind: sessionmodel.Connection, Provider: "ssh", Title: "private dormant connection", CWD: t.TempDir(), CreatedBy: uid, Meta: json.RawMessage(`{}`)})
		bootRecoveryMust(t, e)
		old.session = session.ID
		installBootRecoveryJournal(t, db, old)
	})
	if got := bootRecoveryJournal(t, f.store); !reflect.DeepEqual(got, []string{"run", "manager"}) {
		t.Fatalf("source initial Run→Manager phase order: %v", got)
	}
	bootRecoveryMust(t, f.app.startBackground(ctx))
	until := time.Now().Add(4 * time.Second)
	for {
		row, e := workflows.NewStore(f.store).GetRun(ctx, old.workflow)
		bootRecoveryMust(t, e)
		if row.Status == workflows.RunSuccess {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("actual resumed transform never passed global recovery barrier: status%s error%v journal%v", row.Status, row.Error, bootRecoveryJournal(t, f.store))
		}
		time.Sleep(5 * time.Millisecond)
	}
	want := []string{"failed", "error", "error", "interrupted", "paused", "stopped", "error", "success"}
	if got := bootRecoveryStatuses(t, f.store, old); !reflect.DeepEqual(got, want) {
		t.Fatal("old life unsettled", got, want)
	}
	expectedJournal := []string{"run", "manager", "review", "personal", "api", "goal", "swarm", "scheduled", "workflow"}
	if got := bootRecoveryJournal(t, f.store); !reflect.DeepEqual(got, expectedJournal) {
		t.Fatal("source global recovery order", got, expectedJournal)
	}
	terminalWant := []string{"completed", "done", "ok", "completed", "stopped", "done", "ok", "success"}
	if got := bootRecoveryStatuses(t, f.store, terminal); !reflect.DeepEqual(got, terminalWant) {
		t.Fatal("completed old work changed", got)
	}
	fresh := seedBootRecoveryRows(t, f.store, wid, uid, false)
	// Do not leave a pending transform for a supervisor to discover: source
	// recovery must not run again, and all other fresh rows are live markers.
	_, e := workflows.NewStore(f.store).UpdateRun(ctx, fresh.workflow, workflows.RunSuccess, []workflows.NodeRunState{}, nil, true)
	bootRecoveryMust(t, e)
	before := bootRecoveryStatuses(t, f.store, fresh)
	journalBefore := bootRecoveryJournal(t, f.store)
	bootRecoveryMust(t, f.app.startBackground(ctx))
	if got := bootRecoveryStatuses(t, f.store, fresh); !reflect.DeepEqual(got, before) {
		t.Fatal("second Start reaped current-life work", got, before)
	}
	if got := bootRecoveryJournal(t, f.store); !reflect.DeepEqual(got, journalBefore) {
		t.Fatal("second Start replayed recovery", got, journalBefore)
	}
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("private recovery fixture launched a child")
	}
}
