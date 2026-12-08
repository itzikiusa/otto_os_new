package issues

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func poolAccount(base string) IssueAccount {
	return IssueAccount{Provider: Jira, BaseURL: base, Email: "fixture@example.com", Label: "private"}
}
func TestScopedClientPoolFactories(t *testing.T) {
	a, b := NewClientPool(), NewClientPool()
	defer a.CloseIdleConnections()
	defer b.CloseIdleConnections()
	account := poolAccount("http://127.0.0.1:1")
	aj := a.TrackerForAccount(account, "fixture").AsJira()
	aj2 := a.TrackerForAccount(account, "fixture").AsJira()
	bj := b.TrackerForAccount(account, "fixture").AsJira()
	global := NewTrackerForAccount(account, "fixture").AsJira()
	if aj.t.http != aj2.t.http || aj.t.http == bj.t.http || aj.t.http == global.t.http {
		t.Fatal("client pool scope lost")
	}
	cf, e := a.ConfluenceForAccount(account, "fixture")
	if e != nil || cf.t.http != aj.t.http {
		t.Fatal(cf, e)
	}
	account.Provider = Linear
	l1 := a.TrackerForAccount(account, "lin_api_one").linear
	l2 := a.TrackerForAccount(account, "oauth-two").linear
	if l1.http != l2.http || l1.http == b.TrackerForAccount(account, "lin_api_one").linear.http {
		t.Fatal("Linear source shared host pool scope lost")
	}
	if _, e = a.ConfluenceForAccount(account, "lin_api_one"); e == nil {
		t.Fatal("Linear credential allowed into Confluence")
	}
}
func TestScopedClientPoolClosePreservesOtherPoolAndInFlight(t *testing.T) {
	ctx := context.Background()
	started, release := make(chan struct{}), make(chan struct{})
	closed := make(chan string, 16)
	var mu sync.Mutex
	addresses := map[string][]string{}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addresses[r.URL.Path] = append(addresses[r.URL.Path], r.RemoteAddr)
		mu.Unlock()
		if r.URL.Path == "/rest/api/3/issue/hold" {
			close(started)
			<-release
		}
		fmt.Fprint(w, `{"key":"K-1","fields":{"summary":"fixture","status":{"name":"ok"},"issuetype":{"name":"Task"}}}`)
	}))
	s.Config.ConnState = func(c net.Conn, st http.ConnState) {
		if st == http.StateClosed {
			closed <- c.RemoteAddr().String()
		}
	}
	s.Start()
	defer s.Close()
	a, b := NewClientPool(), NewClientPool()
	defer a.CloseIdleConnections()
	defer b.CloseIdleConnections()
	ca, cb := a.TrackerForAccount(poolAccount(s.URL), "a"), b.TrackerForAccount(poolAccount(s.URL), "b")
	if _, e := ca.GetIssue(ctx, "a"); e != nil {
		t.Fatal(e)
	}
	if _, e := cb.GetIssue(ctx, "b"); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	addrA, addrB := addresses["/rest/api/3/issue/a"][0], addresses["/rest/api/3/issue/b"][0]
	mu.Unlock()
	a.CloseIdleConnections()
	select {
	case got := <-closed:
		if got != addrA {
			t.Fatal("closed another pool", got, addrA, addrB)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("owned idle connection retained")
	}
	if _, e := cb.GetIssue(ctx, "b"); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	reuse := addresses["/rest/api/3/issue/b"][1]
	mu.Unlock()
	if reuse != addrB {
		t.Fatal("unrelated pool idle connection disrupted", addrB, reuse)
	}
	done := make(chan error, 1)
	go func() { _, e := ca.GetIssue(ctx, "hold"); done <- e }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	a.CloseIdleConnections()
	close(release)
	select {
	case e := <-done:
		if e != nil {
			t.Fatal("in-flight request interrupted", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight request did not complete")
	}
	a.CloseIdleConnections()
	if _, e := ca.GetIssue(ctx, "after-close"); e != nil {
		t.Fatal("pool should retain ordinary HTTP reuse semantics", e)
	}
}
func TestScopedClientPoolConcurrentClose(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"key":"K-1","fields":{}}`) }))
	defer s.Close()
	p := NewClientPool()
	defer p.CloseIdleConnections()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Go(func() {
			for j := 0; j < 5; j++ {
				if _, e := p.TrackerForAccount(poolAccount(s.URL), "fixture").GetIssue(context.Background(), "K-1"); e != nil {
					t.Error(e)
				}
			}
		})
	}
	wg.Go(func() {
		for i := 0; i < 12; i++ {
			p.CloseIdleConnections()
		}
	})
	wg.Wait()
}
