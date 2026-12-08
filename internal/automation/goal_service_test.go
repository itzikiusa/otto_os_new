package automation

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/proof"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func goalServiceFixture(t *testing.T) (*GoalService, *GoalLoopsRepo, GoalOptions, GoalLoop) {
	t.Helper()
	_, scheduled := scheduledServiceFixture(t)
	repo := NewGoalLoopsRepo(scheduled.Tasks.store)
	loop, e := repo.Create(context.Background(), NewGoalLoop{WorkspaceID: "ws", Name: "private goal", RepoPath: t.TempDir(), CreatedBy: "owner", Definition: GoalLoopDefinition{Title: "private goal"}, Limits: DefaultGoalLoopLimits(), Config: DefaultGoalLoopConfig()})
	must(t, e)
	home := t.TempDir()
	catalog := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) { return home, k == "HOME" }, ResolvesOnPath: func(string) bool { return false }})
	roles, e := NewGoalRoles(context.Background(), GoalRoleOptions{Goals: repo, Manager: scheduled.Manager, Runs: scheduled.Runs, Providers: scheduled.Providers, Workspaces: scheduled.Workspaces, Registry: NewGoalRegistry(), ProviderRegistry: catalog, TempDir: t.TempDir()})
	must(t, e)
	t.Cleanup(roles.Close)
	proofs, e := proof.New(proof.Options{Store: repo.store, Events: scheduled.Events})
	must(t, e)
	options := GoalOptions{Roles: roles, Proof: proofs, Events: scheduled.Events, Notices: scheduled.Notices, DataDir: scheduled.DataDir}
	service, e := NewGoalService(context.Background(), options)
	must(t, e)
	t.Cleanup(service.Close)
	return service, repo, options, loop
}
func TestGoalServiceZeroBudgetAndLiveClaimNeverProvisionOrLaunch(t *testing.T) {
	service, repo, options, loop := goalServiceFixture(t)
	ctx := context.Background()
	loop.Limits.MaxRuntimeSecs = 0
	must(t, repo.SetLimits(ctx, loop.ID, loop.Limits))
	e := service.Start(ctx, loop.ID)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Conflict || domain.Detail != "this loop has no runtime left" {
		t.Fatal(e)
	}
	row, e := repo.Get(ctx, loop.ID)
	must(t, e)
	if row.Status != GoalDraft || row.Branch != nil || service.ActiveLoops() != 0 {
		t.Fatal(row)
	}
	if _, e = os.Stat(filepath.Join(options.DataDir, "goal-loops")); !os.IsNotExist(e) {
		t.Fatal("spent budget touched workspace", e)
	}
	loop.Limits.MaxRuntimeSecs = 60
	must(t, repo.SetLimits(ctx, loop.ID, loop.Limits))
	service.o.Roles.o.Registry.replace(loop.ID, NewGoalControl())
	if e = service.Start(ctx, loop.ID); e == nil || !strings.Contains(e.Error(), "still active or stopping") {
		t.Fatal(e)
	}
	service.o.Roles.o.Registry.deregister(loop.ID, service.o.Roles.o.Registry.current(loop.ID))
}
func TestGoalServiceActualCostGateBlocksBeforeAnyIterationOrAgent(t *testing.T) {
	service, repo, options, loop := goalServiceFixture(t)
	ctx := context.Background()
	config := loop.Config
	config.Mode = "research"
	must(t, repo.UpdateSettings(ctx, loop.ID, nil, nil, &config))
	limits := loop.Limits
	limits.MaxCostUSD = pointer(0.0)
	must(t, repo.SetLimits(ctx, loop.ID, limits))
	must(t, service.Start(ctx, loop.ID))
	until := time.Now().Add(3 * time.Second)
	var row GoalLoop
	for time.Now().Before(until) {
		var e error
		row, e = repo.Get(ctx, loop.ID)
		must(t, e)
		if row.Status == GoalBlocked && service.ActiveLoops() == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if row.Status != GoalBlocked || row.IterationsStarted != 0 || row.Summary == nil || *row.Summary != "Per-loop cost accounting is unavailable. Remove the cost limit and use iteration/runtime limits to resume." {
		t.Fatal(row)
	}
	var sessions int
	must(t, repo.store.Reader.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions))
	if sessions != 0 {
		t.Fatal("cost gate launched agent", sessions)
	}
	if row.WorktreePath == nil || row.Branch == nil || *row.Branch != "" {
		t.Fatal(row)
	}
	file := filepath.Join(*row.WorktreePath, "owned-findings.md")
	must(t, os.WriteFile(file, []byte("retain"), 0600))
	must(t, service.Stop(ctx, loop.ID))
	row, e := repo.Get(ctx, loop.ID)
	must(t, e)
	if row.Status != GoalStopped {
		t.Fatal(row)
	}
	body, e := os.ReadFile(file)
	must(t, e)
	if string(body) != "retain" {
		t.Fatal("Stop discarded retained work", string(body))
	}
	service.Close()
	if e = service.Start(ctx, loop.ID); e == nil {
		t.Fatal("closed service admitted controller")
	}
	if _, e = os.Stat(options.DataDir); e != nil {
		t.Fatal(e)
	}
}
func TestGoalServiceRequiresRealProofSameStoreAndRefusesValidationProfile(t *testing.T) {
	_, repo, options, _ := goalServiceFixture(t)
	for i := 0; i < 5; i++ {
		bad := options
		switch i {
		case 0:
			bad.Roles = nil
		case 1:
			bad.Proof = nil
		case 2:
			bad.Events = nil
		case 3:
			bad.Notices = nil
		case 4:
			bad.DataDir = "relative"
		}
		if service, e := NewGoalService(context.Background(), bad); e == nil {
			service.Close()
			t.Fatal(i)
		}
	}
	other, _ := scheduledFixture(t)
	bus := options.Events
	foreign, e := proof.New(proof.Options{Store: other.store, Events: bus})
	must(t, e)
	bad := options
	bad.Proof = foreign
	if service, e := NewGoalService(context.Background(), bad); e == nil {
		service.Close()
		t.Fatal("foreign proof state accepted")
	}
	must(t, os.WriteFile(filepath.Join(options.DataDir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private validation marker"), 0600))
	if service, e := NewGoalService(context.Background(), options); e == nil {
		service.Close()
		t.Fatal("validation profile admitted automation")
	} else if !strings.Contains(e.Error(), "explicit adoption") {
		t.Fatal(e)
	}
	var n int
	must(t, repo.store.Reader.QueryRow(`SELECT COUNT(*) FROM goal_loop_iterations`).Scan(&n))
	if n != 0 {
		t.Fatal(n)
	}
}

func TestGoalServiceRejectsUninitializedRequiredLeafWithoutPanic(t *testing.T) {
	_, _, options, _ := goalServiceFixture(t)
	for _, which := range []string{"roles", "proof"} {
		t.Run(which, func(t *testing.T) {
			bad := options
			if which == "roles" {
				bad.Roles = &GoalRoles{}
			} else {
				bad.Proof = &proof.Service{}
			}
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("invalid concrete dependency panicked: %v", p)
				}
			}()
			service, e := NewGoalService(context.Background(), bad)
			if e == nil {
				service.Close()
				t.Fatal("uninitialized required leaf accepted")
			}
		})
	}
}
