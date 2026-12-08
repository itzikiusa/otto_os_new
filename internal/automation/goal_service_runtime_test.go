//go:build automation_goal_roles

package automation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/proof"
	"otto/internal/sessionmodel"
	"otto/internal/usage/budget"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only actual PTY protocol. Every reply is encoding/json generated and
// every output file is published by the private executable after real input.
func goalControllerPrivateScript(t *testing.T, diagnostic string) string {
	t.Helper()
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	encode := func(v any) string { raw, e := json.Marshal(v); must(t, e); return quote(string(raw)) }
	definition, e := sourceJSON(GoalLoopDefinition{Title: "private draft", AcceptanceCriteria: []AcceptanceCriterion{{ID: "private", Text: "private source report", Verify: "private report exists", VerifyKind: "manual"}}})
	must(t, e)
	return "#!/bin/sh\ndiag=" + quote(diagnostic) + "\nplan=" + encode(map[string]string{"result": "private plan"}) + "\nevaluation=" + encode(map[string]string{"result": `{"progress_pct":100,"verdict":"achieved","criteria":[{"id":"private","met":true,"evidence":"private executor report"}],"feedback":"complete","rationale":"private actual evidence"}`}) + "\ndigest=" + encode(map[string]string{"result": "private context digest"}) + "\ndefinition=" + encode(map[string]string{"result": string(definition)}) + "\nexecutor=" + encode(map[string]any{"summary": "private executor complete", "changed_files": []string{"findings.md"}, "notes": "owned fixture only", "blockers": []string{}}) + "\n" + `
printf 'private controller ready\n'
esc=$(printf '\033')
reply=$plan
hang=0
while IFS= read -r line; do
 printf 'READ <%s>\n' "$line" >> "$diag"
 case "$line" in *GOAL_PRIVATE_HANG*) hang=1 ;; esac
 case "$line" in
 *'## Rough goal'*) reply=$definition ;;
 *'Reply with ONLY a JSON object: {"progress_pct"'*) reply=$evaluation ;;
 *'Compress the running context plus this iteration'*) reply=$digest ;;
 esac
 case "$line" in
 *'then atomically rename it to '*'result.json'*)
  path=${line##*then atomically rename it to }
  path=${path%% *}
  path=${path%%"$esc"*}
  path=${path%.}
  printf 'ROLE <%s>\n' "$path" >> "$diag"
  while [ "$hang" = 1 ]; do /bin/sleep 0.05; done
  printf '%s' "$reply" > "$path.tmp"
  /bin/mv "$path.tmp" "$path"
 ;;
 */otto-goalloop-*.json*)
  path=${line%%"$esc"*}
  case "$path" in /*/otto-goalloop-*.json)
   printf 'EXECUTOR <%s>\n' "$path" >> "$diag"
   while [ "$hang" = 1 ]; do /bin/sleep 0.05; done
   printf 'private source findings\n' > findings.md
   printf '%s' "$executor" > "$path.tmp"
   /bin/mv "$path.tmp" "$path"
  ;; esac
 ;;
 esac
done
`
}

func actualGoalControllerFixture(t *testing.T) (*GoalService, *GoalLoopsRepo, GoalLoop) {
	t.Helper()
	roles, repo, loop := actualGoalRolesProtocolFixture(t, true)
	bus, e := events.NewBus(128)
	must(t, e)
	t.Cleanup(bus.Close)
	nr, e := notifications.New(repo.store)
	must(t, e)
	ns, e := notifications.NewService(nr, bus)
	must(t, e)
	notices, e := NewRunNotices(context.Background(), RunNoticeOptions{Store: repo.store, Notifications: ns, Events: bus})
	must(t, e)
	t.Cleanup(notices.Close)
	ps, e := proof.New(proof.Options{Store: repo.store, Events: bus})
	must(t, e)
	service, e := NewGoalService(context.Background(), GoalOptions{Roles: roles, Proof: ps, Events: bus, Notices: notices, DataDir: t.TempDir()})
	must(t, e)
	t.Cleanup(service.Close)
	config := loop.Config
	config.Mode = "research"
	config.Planner.Provider = "fixture"
	config.Evaluator.Provider = "fixture"
	config.Digester.Provider = "fixture"
	config.Definer.Provider = "fixture"
	config.Executors[0].Provider = "fixture"
	limits := loop.Limits
	limits.MaxRuntimeSecs = 40
	limits.PerPhaseTimeoutSecs = 8
	limits.MaxAttemptsPerExecutor = 1
	must(t, repo.UpdateSettings(context.Background(), loop.ID, nil, &limits, &config))
	// Existing source DAO has immutable definition; this fixture establishes its
	// actual persisted criterion before any service launch, not a callback result.
	definition := loop.Definition
	definition.AcceptanceCriteria = []AcceptanceCriterion{{ID: "private", Text: "private source report", Verify: "private report exists", VerifyKind: "manual"}}
	raw, e := sourceJSON(definition)
	must(t, e)
	_, e = repo.store.Writer.Exec(`UPDATE goal_loops SET definition_json=? WHERE id=?`, string(raw), loop.ID)
	must(t, e)
	loop, e = repo.Get(context.Background(), loop.ID)
	must(t, e)
	t.Cleanup(func() {
		if t.Failed() {
			row, e := repo.Get(context.Background(), loop.ID)
			if e == nil {
				t.Logf("private goal status=%s phase=%s iterations=%d summary=%v", row.Status, row.Phase, row.IterationsStarted, row.Summary)
			}
			detail, e := repo.GetDetail(context.Background(), loop.ID)
			if e == nil {
				for _, it := range detail.Iterations {
					t.Logf("private iteration %d status=%s agents=%+v evaluation=%+v", it.Idx, it.Status, it.Agents, it.Evaluation)
				}
			}
		}
	})
	return service, repo, loop
}
func waitActualGoal(t *testing.T, service *GoalService, repo *GoalLoopsRepo, id string, status GoalLoopStatus) GoalLoop {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		row, e := repo.Get(context.Background(), id)
		must(t, e)
		if row.Status == status && service.ActiveLoops() == 0 {
			return row
		}
		time.Sleep(10 * time.Millisecond)
	}
	row, e := repo.Get(context.Background(), id)
	must(t, e)
	t.Fatalf("private goal expected %s got %s/%s active=%d", status, row.Status, row.Phase, service.ActiveLoops())
	return row
}
func TestGoalControllerRuntimeActualPlanExecuteEvaluateDigestProof(t *testing.T) {
	service, repo, loop := actualGoalControllerFixture(t)
	must(t, service.Start(context.Background(), loop.ID))
	row := waitActualGoal(t, service, repo, loop.ID, GoalSucceeded)
	if row.IterationsStarted != 1 || row.ProgressPct != 100 || row.ContextDigest != "private context digest" || row.RunStartedAt != nil {
		t.Fatal(row)
	}
	detail, e := repo.GetDetail(context.Background(), loop.ID)
	must(t, e)
	if len(detail.Iterations) != 1 {
		t.Fatal(detail.Iterations)
	}
	iter := detail.Iterations[0]
	if iter.Status != "done" || iter.Plan != "private plan" || iter.Evaluation == nil || iter.Evaluation.Verdict != "achieved" || len(iter.Agents) != 4 {
		t.Fatal(iter)
	}
	for _, agent := range iter.Agents {
		if agent.Status != "done" || agent.SessionID == nil {
			t.Fatal(agent)
		}
		session, e := service.o.Roles.o.Manager.Get(context.Background(), *agent.SessionID)
		must(t, e)
		if session.Status != sessionmodel.Exited || service.o.Roles.o.Manager.IsLive(session.ID) {
			t.Fatal("retained live session", session)
		}
	}
	if row.WorktreePath == nil {
		t.Fatal(row)
	}
	report, e := os.ReadFile(filepath.Join(*row.WorktreePath, "findings.md"))
	must(t, e)
	if string(report) != "private source findings\n" {
		t.Fatal(string(report))
	}
	pack, e := service.o.Proof.Repository().FindByWorkItem(context.Background(), proof.WorkItemGoalLoop, loop.ID)
	must(t, e)
	if pack == nil || pack.Status == proof.StatusPassed {
		t.Fatal("manual report must not fabricate passing test evidence", pack)
	}
}
func TestGoalControllerRuntimeActualStopExecutorPreservesFiles(t *testing.T) {
	service, repo, loop := actualGoalControllerFixture(t)
	config := loop.Config
	config.Executors[0].PromptExtra = "GOAL_PRIVATE_HANG"
	must(t, repo.UpdateSettings(context.Background(), loop.ID, nil, nil, &config))
	must(t, service.Start(context.Background(), loop.ID))
	deadline := time.Now().Add(15 * time.Second)
	sid := ""
	for time.Now().Before(deadline) {
		iter, e := repo.GetIteration(context.Background(), loop.ID, 1)
		if e == nil && len(iter.Agents) > 0 && iter.Agents[0].SessionID != nil {
			sid = *iter.Agents[0].SessionID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if sid == "" {
		t.Fatal("executor never published")
	}
	row, e := repo.Get(context.Background(), loop.ID)
	must(t, e)
	if row.WorktreePath == nil {
		t.Fatal(row)
	}
	retained := filepath.Join(*row.WorktreePath, "retain.txt")
	must(t, os.WriteFile(retained, []byte("private retained work"), 0600))
	must(t, service.Stop(context.Background(), loop.ID))
	waitActualGoal(t, service, repo, loop.ID, GoalStopped)
	if service.o.Roles.o.Manager.IsLive(sid) {
		t.Fatal("Stop returned live executor")
	}
	raw, e := os.ReadFile(retained)
	must(t, e)
	if string(raw) != "private retained work" {
		t.Fatal(string(raw))
	}
}

func TestGoalControllerRuntimeHTTPActualDefineAndAutostart(t *testing.T) {
	service, repo, loop := actualGoalControllerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	_, e := repo.store.Writer.ExecContext(ctx, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','owner','editor')`)
	must(t, e)
	token, _, e := auth.New(repo.store).IssueAPIToken(ctx, loop.CreatedBy, nil)
	must(t, e)
	budgets, e := budget.New(repo.store, goalUnusedSpend{})
	must(t, e)
	handler, e := NewGoalHTTP(GoalHTTPOptions{Service: service, Budget: budgets, Resolve: func(r *http.Request) (auth.Context, error) {
		return auth.New(repo.store).Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Policy: NewGoalHTTPPolicy(repo.store, func(*http.Request, auth.Context, string) error { return nil })})
	must(t, e)
	call := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	draftResponse := call("/api/v1/workspaces/ws/goal-loops/define", `{"provider":"fixture","mode":"research","seed":"private draft","repo_path":"/unused/private/research"}`)
	scheduledStatus(t, draftResponse, 200)
	var draft GoalLoopDraft
	must(t, json.Unmarshal(draftResponse.Body.Bytes(), &draft))
	if draft.Definition.Title != "private draft" || draft.SuggestedConfig.Mode != "research" || draft.SuggestedConfig.Definer.Provider != "fixture" {
		t.Fatal(draft)
	}
	before, e := repo.ListByWorkspace(ctx, loop.WorkspaceID)
	must(t, e)
	if len(before) != 1 {
		t.Fatal("define created a goal", before)
	}
	config := loop.Config
	raw, e := sourceJSON(map[string]any{"name": "HTTP actual private goal", "repo_path": loop.RepoPath, "definition": draft.Definition, "limits": loop.Limits, "config": config, "autostart": true})
	must(t, e)
	row := goalHTTPRow(t, call("/api/v1/workspaces/ws/goal-loops", string(raw)))
	finished := waitActualGoal(t, service, repo, row.ID, GoalSucceeded)
	if finished.IterationsStarted != 1 || len(finished.Definition.AcceptanceCriteria) != 2 || finished.CreatedBy != "owner" {
		t.Fatal(finished)
	}
	iterations, e := repo.GetDetail(ctx, row.ID)
	must(t, e)
	if len(iterations.Iterations) != 1 || iterations.Iterations[0].Evaluation == nil || iterations.Iterations[0].Evaluation.Verdict != "achieved" {
		t.Fatal(iterations)
	}
	// Research creation adds the reserved actual shell criterion; source Verify
	// executes test -s findings.md and records its real result, never a mock.
	commandSeen := false
	for _, c := range iterations.Iterations[0].Evaluation.Criteria {
		if c.ID == "otto-research-report" {
			commandSeen = c.Met && c.Evidence == "verify command exited 0"
		}
	}
	if !commandSeen {
		t.Fatal("research verification did not execute", iterations.Iterations[0].Evaluation)
	}
}
