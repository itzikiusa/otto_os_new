//go:build otto_skilleval_runtime && !otto_git_plugin_only

package skilleval

import (
	"context"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orchestrator"
	"otto/internal/proof"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

// ROOT ONLY: actual owned Git worktrees + local executable PTYs under the real
// sandbox. This is not a commercial provider, remote repo, or user-profile test.
func TestActualSkillEvalPipelineUsesManagedImplementationValidationAndProof(t *testing.T) {
	if os.Getenv("OTTO_TEST_SKILL_EVAL_RUNTIME") != "1" {
		t.Skip("root-only actual managed Skill Eval fixture")
	}
	for _, malformed := range []bool{false, true} {
		t.Run(map[bool]string{false: "clean", true: "malformed_validator"}[malformed], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			user, e := identity.New(db).Create(ctx, "fixture", "unused-private-hash", "Fixture", false)
			if e != nil {
				t.Fatal(e)
			}
			work := workspaces.New(db)
			ws, e := work.Create(ctx, "private", t.TempDir(), user.ID)
			if e != nil {
				t.Fatal(e)
			}
			home, data := t.TempDir(), t.TempDir()
			result := filepath.Join(ws.RootPath, "owned-output")
			if e = os.MkdirAll(result, 0700); e != nil {
				t.Fatal(e)
			}
			script := filepath.Join(t.TempDir(), "owned-skill-agent")
			validationAction := `printf '%s' '[]' > "$line.tmp"
  mv "$line.tmp" "$line"
  printf 'private validation published\n'`
			completionCase := ""
			if malformed {
				// A real TUI consumes the whole pasted prompt and its submit before
				// completing. Remember the path, then acknowledge the final line.
				validationAction = `pending_validation="$line"`
				completionCase = `
 *'Writing the file is the LAST thing you do.'*)
  if [ -n "$pending_validation" ]; then
   printf 'source prompt consumed\n' > ./private-validation-ack
   printf '%s' '[{}]' > "$pending_validation.tmp"
   mv "$pending_validation.tmp" "$pending_validation"
   printf 'private validation full prompt acknowledged\n'
   exit 0
  fi
 ;;
`
			}
			body := `#!/bin/sh
stty -icanon min 1 time 0
printf 'private Skill Eval ready\n'
while IFS= read -r line; do
 case "$line" in
 /*otto-skilleval-*-impl-*.txt)
  printf 'private implementation\n' > ./private-change.txt
  printf 'Implemented the private fixture change.' > "$line.tmp"
  mv "$line.tmp" "$line"
  printf 'private implementation published\n'
 ;;
 /*otto-skilleval-*-val*.txt)
  ` + validationAction + `
 ;;
` + completionCase + `
 esac
done
`
			if e = os.WriteFile(script, []byte(body), 0700); e != nil {
				t.Fatal(e)
			}
			bus, e := events.NewBus(64)
			if e != nil {
				t.Fatal(e)
			}
			defer bus.Close()
			reg := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: script, Args: []string{}}}, meta.Host{})
			manager := sessionmanager.New(sessionsrepo.New(db), bus, reg, sessionmanager.Options{Home: home, DataDir: data})
			defer func() {
				cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				if _, _, e := manager.ShutdownForRestart(cleanup); e != nil {
					t.Error(e)
				}
			}()
			turns := agentrun.NewService(manager)
			defer turns.Close(context.Background())
			runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(t.TempDir(), "unused-headless"), Home: home, Lifecycle: context.Background()})
			if e != nil {
				t.Fatal(e)
			}
			runner.Close()
			resolver, e := providerresolve.New(db, reg)
			if e != nil {
				t.Fatal(e)
			}
			p, e := proof.New(proof.Options{Store: db, Events: bus})
			if e != nil {
				t.Fatal(e)
			}
			evals := skillrepo.NewEvals(db)
			git := gitservice.NewStore(db)
			opts := gitservice.Options{Environment: []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}
			scoring, e := skillevalscore.New(skillevalscore.Options{Store: db, Evals: evals, Proof: p, Git: git, Events: bus, GitOptions: opts})
			if e != nil {
				t.Fatal(e)
			}
			lib := contextengine.NewLibrary(t.TempDir())
			if e = lib.PutSkill("fixture", "---\nname: fixture\ndescription: private fixture\n---\nImplement the private task."); e != nil {
				t.Fatal(e)
			}
			r, e := NewRuntime(context.Background(), RuntimeOptions{Store: db, Evals: evals, Golden: skillrepo.NewGoldenTasks(db), Matrices: skillrepo.NewMatrices(db), Workspaces: work, Roles: access.NewRoleChecker(db), Manager: manager, Turns: turns, Orchestrator: orchestrator.NewOrchestrator(runner), Registry: reg, Resolver: resolver, Library: lib, Trust: sessionmanager.NewTrustStore(home), Scoring: scoring, Proof: p, Git: git, Events: bus, Home: home, ProviderHome: &home, TempDir: result, ScratchDir: filepath.Join(ws.RootPath, "owned-scratch"), GitOptions: opts})
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
				defer stop()
				if e := r.Close(cleanup); e != nil {
					t.Error(e)
				}
			}()
			q := skillmodel.StartSkillEvalReq{Source: skillmodel.SkillSourceReq{Kind: "library", Reference: "fixture"}, Task: "Implement a private text fixture.", ImplCLI: "fixture", Iterations: 1, ValidatorPasses: 1, Mode: "generate", Validations: []skillmodel.SkillEvalValidationCfg{{Name: "correctness", Providers: []string{"fixture"}, Criteria: "Check the private text change."}}}
			v, e := r.Start(ctx, user, ws.ID, q)
			if e != nil {
				t.Fatal(e)
			}
			if e = r.Wait(ctx, v.ID); e != nil {
				diagnoseActualEval(t, r, v.ID)
				t.Fatal(e)
			}
			got, e := r.Get(ctx, user, v.ID)
			if e != nil {
				t.Fatal(e)
			}
			if got.Status != skillmodel.EvalDone || len(got.Iterations) != 1 {
				diagnoseActualEval(t, r, v.ID)
				t.Fatal(got)
			}
			it := got.Iterations[0]
			if it.ImplSessionID == nil || it.WorktreePath == nil || len(it.Agents) != 1 || it.Agents[0].SessionID == nil || it.Scoring == nil || it.ProofPackID == nil {
				t.Fatal(it)
			}
			wantStatus, wantScore, wantArtifact := "done", float64(100), proof.ArtifactPassed
			if malformed {
				wantStatus, wantScore, wantArtifact = "error", 0, proof.ArtifactFailed
			}
			if it.Agents[0].Status != wantStatus || it.Agents[0].Score != wantScore || it.Scoring.Review.Score != wantScore {
				t.Fatal(it)
			}
			arts, e := p.Repository().ListArtifacts(ctx, *it.ProofPackID)
			if e != nil {
				t.Fatal(e)
			}
			found := false
			for _, a := range arts {
				if a.Kind == proof.ArtifactReview {
					found = true
					if a.Status != wantArtifact {
						t.Fatal(a)
					}
				}
			}
			if !found {
				t.Fatal("actual Review evidence missing")
			}
			if b, e := os.ReadFile(filepath.Join(*it.WorktreePath, "private-change.txt")); e != nil || string(b) != "private implementation\n" {
				t.Fatal(string(b), e)
			}
			if malformed {
				if ack, e := os.ReadFile(filepath.Join(*it.WorktreePath, "private-validation-ack")); e != nil || string(ack) != "source prompt consumed\n" {
					t.Fatal("malformed fixture did not acknowledge the full submitted prompt", string(ack), e)
				}
			}
			// Source retains successful sessions for inspection; fixture cleanup archives
			// them explicitly before the shared manager/store are shut down.
			for _, id := range []string{*it.ImplSessionID, *it.Agents[0].SessionID} {
				if _, e = manager.Archive(ctx, id); e != nil {
					t.Fatal(e)
				}
			}
			if manager.LiveCount() != 0 {
				t.Fatal("private sessions retained after explicit archive", manager.LiveCount())
			}
		})
	}
}
func diagnoseActualEval(t *testing.T, r *Runtime, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	v, e := r.o.Evals.GetEval(ctx, id)
	t.Logf("private actual eval=%+v error=%v", v, e)
	for _, it := range v.Iterations {
		ids := []*string{it.ImplSessionID}
		for _, a := range it.Agents {
			ids = append(ids, a.SessionID)
		}
		for _, sid := range ids {
			if sid != nil {
				if h := r.o.Manager.LiveHandle(*sid); h != nil {
					tail := h.Scrollback(150)
					if len(tail) > 4096 {
						tail = tail[len(tail)-4096:]
					}
					t.Logf("private PTY %s bounded tail=%q", *sid, tail)
				}
			}
		}
	}
}
