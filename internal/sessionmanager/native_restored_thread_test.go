//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"context"
	"database/sql"
	"testing"

	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

type restoredNativeController interface {
	HumanResumeNativeThreadChecked(context.Context, string, string, bool, uint64, func(context.Context) error) (sessionmodel.Session, error)
}

// The independent archive-package test drives real BuildSnapshot/Restore. This
// helper sets exactly its inert row/counter boundary around an actual admitted
// peer conversation so subsequent resume must use real stdio thread/resume.
func archiveNativeManagerFixture(t *testing.T) (*Manager, sessionmodel.Session, string, uint64) {
	t.Helper()
	m, repo, _, ws := fixture(t)
	m.options.Isolated = true
	spec, path := nativeThreadCommand(t, ws, "complete-before-ack")
	m.providers.Reload(map[string]any{"codex": map[string]any{"cmd": spec.Program, "args": []string{}}})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{Env: append([][2]string(nil), spec.Env...)}, nil
	})
	row := createNativeManagerRow(t, m, ws, spec, `{"agent_transport":"codex_app_server"}`)
	_ = attachNativeThread(t, m, row.ID)
	turn := requireNativeTurnController(t, m)
	epoch := nativeThreadEpoch(t, m, row.ID)
	if _, e := turn.HumanStartNativeTurnChecked(context.Background(), row.ID, "owner", false, epoch, "archived native question", func(context.Context) error { return nil }); e != nil {
		t.Fatal(e)
	}
	eventually(t, "source native conversation did not complete", func() bool {
		r, e := repo.Get(context.Background(), row.ID)
		return e == nil && r.Status == sessionmodel.Idle
	})
	log := nativeThreadLog(t, path)
	if e := m.Suspend(context.Background(), row.ID); e != nil {
		t.Fatal(e)
	}
	assertNativeManagerChildReaped(t, log.PID)
	e := repo.Pool().WithWrite(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec("UPDATE sessions SET status='exited',provider_session_id=NULL WHERE id=?", row.ID); e != nil {
			return e
		}
		_, e := tx.Exec("UPDATE session_agent_state SET phase='disconnected',active_turn_id='',delivery_unknown=0,epoch=epoch+1 WHERE session_id=?", row.ID)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	return m, row, path, epoch
}

func TestManagerNativeRestoredHistoryReadsWithoutAccountOrHome(t *testing.T) {
	m, row, _, _ := archiveNativeManagerFixture(t)
	m.options.Home = "/unavailable/restore-home"
	m.options.ProviderAccounts = nil
	m.options.ProviderAccountsRoot = "/unavailable/account-root"
	view, e := m.NativeTranscript(context.Background(), row.ID)
	if e != nil || view.SessionID == nil || *view.SessionID != nativeThreadFixtureID || len(view.Turns) != 2 {
		t.Fatalf("inert restored native history lost actual provider identity or requires a profile: %+v %v", view, e)
	}
	if view.Turns[0].Blocks[0].MD != "archived native question" || view.Turns[1].Blocks[0].MD != "Hello world" {
		t.Fatal("restored native history changed", view)
	}
}

func TestManagerNativeRestoredThreadRequiresExplicitCheckedSameIdentityResume(t *testing.T) {
	m, row, path, oldEpoch := archiveNativeManagerFixture(t)
	if e := m.EnsureLive(context.Background(), row.ID); e == nil {
		t.Fatal("generic background EnsureLive activated a provider-ID-cleared restored session")
	}
	api, ok := any(m).(restoredNativeController)
	if !ok {
		t.Fatal("restored native thread has no explicit checked same-identity resume adapter")
	}
	_, e := api.HumanResumeNativeThreadChecked(context.Background(), row.ID, "owner", false, oldEpoch, func(context.Context) error { return nil })
	nativeThreadErrorKind(t, e, core.Conflict)
	n, e := m.repo.NativeState(context.Background(), row.ID)
	if e != nil {
		t.Fatal(e)
	}
	denied := failure(core.Forbidden, "restoring user lacks current input permission")
	_, e = api.HumanResumeNativeThreadChecked(context.Background(), row.ID, "owner", false, n.Epoch, func(context.Context) error { return denied })
	nativeThreadErrorKind(t, e, core.Forbidden)
	if m.IsLive(row.ID) {
		t.Fatal("rejected restored control launched a provider")
	}
	resumed, e := api.HumanResumeNativeThreadChecked(context.Background(), row.ID, "owner", false, n.Epoch, func(context.Context) error { return nil })
	if e != nil || resumed.ProviderSessionID == nil || *resumed.ProviderSessionID != nativeThreadFixtureID {
		t.Fatal("explicit restored resume did not acknowledge original native identity", resumed, e)
	}
	log := nativeThreadLog(t, path)
	if len(log.Requests) != 1 || log.Requests[0].Method != "thread/resume" {
		t.Fatalf("restored conversation silently started another thread: %+v", log.Requests)
	}
	if nativeThreadEpoch(t, m, row.ID) <= n.Epoch {
		t.Fatal("explicit restored resume reused archive authority")
	}
}
