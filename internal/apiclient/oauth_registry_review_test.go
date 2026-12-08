package apiclient

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/secrets"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIndependentOAuthSharedRequestRegistryPrunesReleasedIdentities(t *testing.T) {
	prefix := "private-review-" + core.NewID() + "-"
	for i := 0; i < 100; i++ {
		unlock := guardRequest(fmt.Sprintf("%s%d", prefix, i))
		unlock()
	}
	held := guardRequest(prefix + "held")
	defer held()
	count := 0
	requestGuards.Range(func(key, value any) bool {
		if s, ok := key.(string); ok && strings.HasPrefix(s, prefix) {
			count++
		}
		return true
	})
	// Source request_guard uses otto_core::KeyedLocks; its original
	// released_keys_are_pruned_on_the_next_insert case expects one retained entry.
	if count != 1 {
		t.Fatalf("source prunes completed request identities on next insert: retained%d want1", count)
	}
}

func TestOAuthSharedRequestGuardsKeepQueuedAndLaterCallersOnOneLock(t *testing.T) {
	id := "private-waiter-" + core.NewID()
	first := guardRequest(id)
	var active, overlap atomic.Int32
	var wg sync.WaitGroup
	worker := func() {
		defer wg.Done()
		unlock := guardRequest(id)
		if active.Add(1) != 1 {
			overlap.Store(1)
		}
		for n := 0; n < 50; n++ {
			runtime.Gosched()
		}
		active.Add(-1)
		unlock()
	}
	for n := 0; n < 8; n++ {
		wg.Add(1)
		go worker()
	}
	deadline := time.Now().Add(time.Second)
	for {
		b := make([]byte, 256*1024)
		n := runtime.Stack(b, true)
		if strings.Count(string(b[:n]), "apiclient.guardRequest(") >= 8 {
			break
		}
		if time.Now().After(deadline) {
			first()
			t.Fatal("actual waiters not admitted")
		}
		runtime.Gosched()
	}
	first()
	for n := 0; n < 40; n++ {
		wg.Add(1)
		go worker()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("waiters not joined")
	}
	if overlap.Load() != 0 {
		t.Fatal("a released holder split the live waiter identity")
	}
}

type oauthEditBarrier struct {
	secrets.SecretStore
	entered, release chan struct{}
	once             sync.Once
}

func (s *oauthEditBarrier) Put(key, value string) error {
	if err := s.SecretStore.Put(key, value); err != nil {
		return err
	}
	s.once.Do(func() { close(s.entered); <-s.release })
	return nil
}
func TestOAuthActualSecureEditAndQueuedTokenCommitKeepOneCredentialGuard(t *testing.T) {
	r := testRepo(t)
	store := secrets.NewFileStore(t.TempDir())
	ctx := context.Background()
	q := oauthSaved(t, r, store)
	snapshot, err := r.SnapshotOAuthCredentials(ctx, "w1", q.ID, store)
	if err != nil {
		t.Fatal(err)
	}
	barrier := &oauthEditBarrier{SecretStore: store, entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(barrier.release) }) }
	defer release()
	edited := make(chan error, 1)
	go func() {
		_, err := r.SaveSecureRequest(ctx, "w1", q.ID, UpsertRequest{Name: "Changed", Method: "GET", URL: "https://api.example", Auth: map[string]any{"type": "oauth2", "client_id": "changed-client", "client_secret": "changed-private-secret"}}, barrier)
		edited <- err
	}()
	select {
	case <-barrier.entered:
	case <-time.After(time.Second):
		t.Fatal("edit did not hold actual request guard")
	}
	committed := make(chan error, 1)
	go func() {
		committed <- r.CommitOAuthTokens(ctx, snapshot, store, OAuthTokenSet{AccessToken: "must-not-overwrite-edit", TokenType: "Bearer"})
	}()
	deadline := time.Now().Add(time.Second)
	for {
		b := make([]byte, 256*1024)
		n := runtime.Stack(b, true)
		seen := false
		for _, stack := range strings.Split(string(b[:n]), "\n\n") {
			if strings.Contains(stack, "(*Repository).CommitOAuthTokens") && strings.Contains(stack, "apiclient.guardRequest") {
				seen = true
				break
			}
		}
		if seen {
			break
		}
		if time.Now().After(deadline) {
			release()
			t.Fatal("actual token commit did not queue on edit guard")
		}
		runtime.Gosched()
	}
	release()
	select {
	case err := <-edited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("edit not joined")
	}
	select {
	case err := <-committed:
		if err == nil {
			t.Fatal("stale token overwrote edit")
		}
	case <-time.After(time.Second):
		t.Fatal("commit not joined")
	}
	raw, _, err := store.Get(RequestSecretRef(q.ID))
	if err != nil || !strings.Contains(raw, "changed-private-secret") || strings.Contains(raw, "must-not-overwrite-edit") {
		t.Fatal("changed credential storage not preserved")
	}
}
