package selfcall

import (
	"context"
	"otto/internal/auth"
	"otto/internal/state"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T) (*state.Store, *auth.Repo, *Cache, *atomic.Int64) {
	t.Helper()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "selfcall.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('user','user','synthetic','User',0,'2026-01-01T00:00:00Z'),('other','other','synthetic','Other',0,'2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	repo := auth.New(store)
	clock := &atomic.Int64{}
	epoch := time.Now()
	cache, err := New(ctx, Options{Store: store, Auth: repo, Now: func() time.Time { return epoch.Add(time.Duration(clock.Load())) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	return store, repo, cache, clock
}
func lease(t *testing.T, cache *Cache, label string, session *string) *Lease {
	t.Helper()
	value, err := cache.Lease(context.Background(), "http://127.0.0.1:1", "user", label, session)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(value.Release)
	return value
}
func TestSourceSelfCallReusesOneTokenPerUserPurposeAndDaemon(t *testing.T) {
	store, repo, cache, _ := fixture(t)
	first := lease(t, cache, LabelExec, nil)
	second := lease(t, cache, LabelExec, nil)
	if first.Token() != second.Token() {
		t.Fatal("steady state token not reused")
	}
	for range 20 {
		value := lease(t, cache, LabelExec, nil)
		value.Release()
	}
	var count int
	if err := store.Reader.QueryRow(`SELECT count(*) FROM auth_sessions WHERE user_id='user' AND kind='api'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	credential, err := repo.Authenticate(context.Background(), first.Token())
	if err != nil || credential.EffectiveUser.ID != "user" || credential.ManagedSessionID != nil {
		t.Fatal("actual person authority differs", err)
	}
	refs := lease(t, cache, LabelRefs, nil)
	if refs.Token() == first.Token() {
		t.Fatal("purpose tokens conflated")
	}
	other, err := cache.Lease(context.Background(), "http://127.0.0.1:2", "user", LabelExec, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Release()
	if other.Token() == first.Token() {
		t.Fatal("daemon identities conflated")
	}
}
func TestSourceSelfCallRotationKeepsInFlightTokenUntilLastRelease(t *testing.T) {
	_, repo, cache, clock := fixture(t)
	held := lease(t, cache, LabelExec, nil)
	alsoHeld := lease(t, cache, LabelExec, nil)
	old := held.Token()
	clock.Store(int64(2 * time.Minute))
	next := lease(t, cache, LabelExec, nil)
	if next.Token() == old {
		t.Fatal("aged token reused")
	}
	held.Release()
	held.Release()
	if _, err := repo.Authenticate(context.Background(), old); err != nil {
		t.Fatal("one holder lost credential", err)
	}
	alsoHeld.Release()
	deadline := time.Now().Add(time.Second)
	for {
		_, err := repo.Authenticate(context.Background(), old)
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("retired token remains valid")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := repo.Authenticate(context.Background(), next.Token()); err != nil {
		t.Fatal("new token revoked", err)
	}
}
func TestSourceSelfCallSweepsOnlyItsExactCrashLabels(t *testing.T) {
	_, repo, cache, _ := fixture(t)
	ctx := context.Background()
	label, mine := LabelExec, "my laptop"
	stale, _, err := repo.IssueAPIToken(ctx, "user", &label)
	if err != nil {
		t.Fatal(err)
	}
	ordinary, _, err := repo.IssueAPIToken(ctx, "user", &mine)
	if err != nil {
		t.Fatal(err)
	}
	current := lease(t, cache, LabelExec, nil)
	if _, err = repo.Authenticate(ctx, stale); err == nil {
		t.Fatal("crash leftover not swept")
	}
	for _, token := range []string{ordinary, current.Token()} {
		if _, err = repo.Authenticate(ctx, token); err != nil {
			t.Fatal("unrelated/current credential removed", err)
		}
	}
}
func TestSourceSelfCallSessionBoundCredentialsAndRevocation(t *testing.T) {
	store, repo, cache, _ := fixture(t)
	ctx := context.Background()
	session := "agent"
	for _, sql := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture','/outside','2026-01-01T00:00:00Z')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('agent','ws','agent','shell','Fixture','idle','/outside','user','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`} {
		if _, err := store.Writer.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	bound := lease(t, cache, LabelExec, &session)
	credential, err := repo.Authenticate(ctx, bound.Token())
	if err != nil || credential.ManagedSessionID == nil || *credential.ManagedSessionID != session {
		t.Fatal("agent class lost", err)
	}
	person := lease(t, cache, LabelExec, nil)
	if person.Token() == bound.Token() {
		t.Fatal("credential classes conflated")
	}
	again := lease(t, cache, LabelExec, &session)
	if again.Token() != bound.Token() {
		t.Fatal("session token not reused")
	}
	if _, err = repo.RevokeSessionTokens(ctx, "user", session); err != nil {
		t.Fatal(err)
	}
	fresh := lease(t, cache, LabelExec, &session)
	if fresh.Token() == bound.Token() {
		t.Fatal("revoked bound credential reused")
	}
	if _, err = repo.Authenticate(ctx, fresh.Token()); err != nil {
		t.Fatal(err)
	}
	if value, err := cache.Lease(ctx, "http://127.0.0.1:1", "other", LabelExec, &session); err == nil {
		value.Release()
		t.Fatal("session belonging to another user bound")
	}
}
func TestSelfCallConcurrentBorrowersNeverReceiveSweptOrRetiredCredentials(t *testing.T) {
	_, repo, cache, _ := fixture(t)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := cache.Lease(context.Background(), "http://127.0.0.1:1", "user", LabelExec, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer value.Release()
			if _, err = repo.Authenticate(context.Background(), value.Token()); err != nil {
				t.Error("borrowed credential unavailable", err)
			}
		}()
	}
	wg.Wait()
}

func TestSelfCallCloseDrainsBorrowedCredentialBeforeRevoking(t *testing.T) {
	_, repo, cache, _ := fixture(t)
	held := lease(t, cache, LabelExec, nil)
	ctx := context.Background()
	done := make(chan struct{})
	go func() { cache.Close(); close(done) }()
	deadline := time.Now().Add(time.Second)
	for {
		value, err := cache.Lease(ctx, "http://127.0.0.1:1", "user", LabelExec, nil)
		if err != nil {
			break
		}
		value.Release()
		if time.Now().After(deadline) {
			t.Fatal("cache did not stop admission")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("Close ended before held lease released")
	default:
	}
	if _, err := repo.Authenticate(ctx, held.Token()); err != nil {
		t.Fatal("Close revoked in-flight authority", err)
	}
	held.Release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close did not join retired credentials")
	}
	if _, err := repo.Authenticate(ctx, held.Token()); err == nil {
		t.Fatal("closed cache credential retained")
	}
}
func TestSourceSelfCallRevokedPersonCredentialFailsUntilReuseExpires(t *testing.T) {
	_, repo, cache, clock := fixture(t)
	current := lease(t, cache, LabelExec, nil)
	ctx := context.Background()
	if err := repo.Revoke(ctx, current.Token()); err != nil {
		t.Fatal(err)
	}
	again := lease(t, cache, LabelExec, nil)
	if again.Token() != current.Token() {
		t.Fatal("source person fast path unexpectedly refreshed revoked token")
	}
	if _, err := repo.Authenticate(ctx, again.Token()); err == nil {
		t.Fatal("revoked person credential authenticated")
	}
	clock.Store(int64(2 * time.Minute))
	fresh := lease(t, cache, LabelExec, nil)
	if fresh.Token() == current.Token() {
		t.Fatal("expired reuse failed to rotate")
	}
	if _, err := repo.Authenticate(ctx, fresh.Token()); err != nil {
		t.Fatal(err)
	}
}

func TestSelfCallCanceledDaemonDoesNotHandOutCachedAuthority(t *testing.T) {
	_, _, cache, _ := fixture(t)
	held := lease(t, cache, LabelExec, nil)
	_ = held
	cache.cancel()
	for range 32 {
		value, err := cache.Lease(context.Background(), "http://127.0.0.1:1", "user", LabelExec, nil)
		if err == nil {
			value.Release()
			t.Fatal("canceled daemon handed out cached authority")
		}
	}
}

func TestCacheReadOnlyLifetimeObservationTracksDaemonCancellation(t *testing.T) {
	_, _, cache, _ := fixture(t)
	lifetime := cache.Lifetime()
	if lifetime == nil || lifetime.Err() != nil {
		t.Fatal("cache lifetime unavailable before shutdown")
	}
	cache.cancel()
	select {
	case <-lifetime.Done():
	case <-time.After(time.Second):
		t.Fatal("cache lifetime observation did not cancel")
	}
}
