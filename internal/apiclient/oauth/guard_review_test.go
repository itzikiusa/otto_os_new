package oauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/apiclient"
	"otto/internal/secrets"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type independentOAuthGateStore struct {
	secrets.SecretStore
	gate    atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *independentOAuthGateStore) Get(key string) (string, bool, error) {
	if g.gate.Load() {
		g.once.Do(func() { close(g.entered) })
		<-g.release
	}
	return g.SecretStore.Get(key)
}
func TestIndependentOAuthRevocationWhileCredentialLockBlocked(t *testing.T) {
	entered, reply := make(chan struct{}), make(chan struct{})
	var replyOnce sync.Once
	releaseReply := func() { replyOnce.Do(func() { close(reply) }) }
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-reply
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"access_token":"private-review-must-not-be-published"}`))
	}))
	defer peer.Close()
	defer releaseReply()
	f := flowFixture(t, peer.URL)
	before, _, e := f.secrets.Get(apiclient.RequestSecretRef(f.request.ID))
	if e != nil {
		t.Fatal(e)
	}
	start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	gate := &independentOAuthGateStore{SecretStore: f.secrets, entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	releaseGate := func() { releaseOnce.Do(func() { close(gate.release) }) }
	defer releaseGate()
	f.s.secrets = gate
	code := "private-review-code"
	done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
	if !ok {
		t.Fatal("claim")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("provider not reached")
	}
	gate.gate.Store(true)
	snapshotDone := make(chan error, 1)
	go func() {
		_, e := f.repo.SnapshotOAuthCredentials(context.Background(), "w", f.request.ID, gate)
		snapshotDone <- e
	}()
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("actual shared request guard was not held")
	}
	releaseReply()
	// Observe the actual waiter rather than guessing that its fresh role/grant
	// lookup has finished. The lock holder is blocked in Get, not in Commit.
	deadline := time.Now().Add(2 * time.Second)
	waiting := false
	for time.Now().Before(deadline) {
		b := make([]byte, 256*1024)
		n := runtime.Stack(b, true)
		stacks := string(b[:n])
		for _, stack := range strings.Split(stacks, "\n\n") {
			if strings.Contains(stack, "(*Repository).CommitOAuthTokens") && strings.Contains(stack, "apiclient.guardRequest") {
				waiting = true
				break
			}
		}
		if waiting {
			break
		}
		runtime.Gosched()
	}
	if !waiting {
		t.Fatal("callback did not reach shared credential-lock admission")
	}
	if _, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='viewer' WHERE workspace_id='w' AND user_id=?`, f.user.ID); e != nil {
		t.Fatal(e)
	}
	releaseGate()
	select {
	case e := <-snapshotDone:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("snapshot not joined")
	}
	select {
	case success := <-done:
		if success {
			t.Error("source reauthorizes after acquiring shared credential guard: revoked actor's token was persisted")
		}
	case <-time.After(time.Second):
		t.Fatal("callback not joined")
	}
	after, _, e := f.secrets.Get(apiclient.RequestSecretRef(f.request.ID))
	if e != nil {
		t.Fatal(e)
	}
	if after != before {
		t.Error("revoked actor changed saved credential blob")
	}
}
