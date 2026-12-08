//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestSourceClientPoolRealSessionReuseAndBorrowedEviction(t *testing.T) {
	var starts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		result := any(map[string]any{"tools": []any{}})
		switch request["method"] {
		case "initialize":
			starts.Add(1)
			result = initializeFixture()
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": result})
	}))
	defer server.Close()
	stamp := time.Unix(1000, 0)
	pool := newClientPool(nil, func() time.Time { return stamp })
	defer pool.Close()
	row := ServerDetail{ID: "s", Transport: "http", URL: &server.URL}
	first, err := pool.Checkout(row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = first.Client().ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	original := first.Client()
	first.Release()
	second, err := pool.Checkout(row)
	if err != nil || second.Client() != original {
		t.Fatal("did not reuse", err)
	}
	if _, err = second.Client().ListTools(context.Background()); err != nil || starts.Load() != 1 {
		t.Fatal(err, starts.Load())
	}
	pool.Evict(row.ID)
	if pool.Len() != 0 || !second.Client().HasLiveSession() {
		t.Fatal("eviction killed active borrower")
	}
	if _, err = second.Client().ListTools(context.Background()); err != nil {
		t.Fatal("borrowed client unusable after eviction", err)
	}
	second.Release()
	second.Release()
	if original.HasLiveSession() {
		t.Fatal("last borrowed ref did not close evicted session")
	}
	third, err := pool.Checkout(row)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Release()
	if _, err = third.Client().ListTools(context.Background()); err != nil || starts.Load() != 2 {
		t.Fatal(err, starts.Load())
	}
}

func TestSourceClientPoolIdleCapacityAndConfigRotation(t *testing.T) {
	stamp := time.Unix(1000, 0)
	pool := newClientPool(nil, func() time.Time { return stamp })
	defer pool.Close()
	row := ServerDetail{ID: "0", Transport: "stdio", Command: "not-executed-by-checkout"}
	held, err := pool.Checkout(row)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	stamp = stamp.Add(5 * time.Minute)
	pool.ReapIdle()
	if pool.Len() != 1 {
		t.Fatal("leased client reaped")
	}
	held.Release()
	pool.ReapIdle()
	if pool.Len() != 0 {
		t.Fatal("idle boundary not reaped")
	}
	var leases []*ClientLease
	for i := 0; i < 33; i++ {
		row.ID = fmt.Sprint(i)
		lease, err := pool.Checkout(row)
		if err != nil {
			t.Fatal(err)
		}
		leases = append(leases, lease)
	}
	if pool.Len() != 33 {
		t.Fatal("source soft cap incorrectly refused/evicted active clients", pool.Len())
	}
	leases[0].Release()
	stamp = stamp.Add(time.Second)
	row.ID = "next"
	next, err := pool.Checkout(row)
	if err != nil {
		t.Fatal(err)
	}
	next.Release()
	if pool.Len() != 33 {
		t.Fatal("idle oldest eviction did not preserve source soft cap", pool.Len())
	}
	row.ID = "1"
	row.Command = "changed"
	changed, err := pool.Checkout(row)
	if err != nil || changed.Client() == leases[1].Client() {
		t.Fatal("changed config reused client", err)
	}
	changed.Release()
	for _, lease := range leases {
		lease.Release()
	}
}

func TestSourceClientPoolConcurrentCheckoutSharesAdmissionAndSecretFailures(t *testing.T) {
	pool := NewClientPool(nil)
	defer pool.Close()
	row := ServerDetail{ID: "s", Transport: "stdio", Command: "never-spawned"}
	const n = 24
	leases := make(chan *ClientLease, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Go(func() {
			lease, err := pool.Checkout(row)
			if err != nil {
				t.Error(err)
				return
			}
			leases <- lease
		})
	}
	wg.Wait()
	close(leases)
	var first *Client
	for lease := range leases {
		if first == nil {
			first = lease.Client()
		}
		if lease.Client() != first {
			t.Error("duplicate admission pool installed")
		}
		lease.Release()
	}
	if pool.Len() != 1 {
		t.Fatal(pool.Len())
	}
	row.HasSecret = true
	if _, err := pool.Checkout(row); err == nil {
		t.Fatal("missing credentials used pooled plaintext client")
	}
	if ago := pool.UsedAgo(row.ID); ago == nil {
		t.Fatal("failed checkout should record recent use before resolving secrets")
	}
}

func TestSourceClientPoolIdleSweepReapsRealOwnedChild(t *testing.T) {
	fixture, trace := stdioFixtureClient(t, nil)
	defer fixture.Close()
	stamp := time.Unix(1000, 0)
	pool := newClientPool(nil, func() time.Time { return stamp })
	defer pool.Close()
	row := ServerDetail{ID: "real-child", Transport: "stdio", Command: fixture.transport.Command, Args: fixture.transport.Args, Env: fixture.transport.Env}
	lease, err := pool.Checkout(row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lease.Client().ListTools(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	stamp = stamp.Add(5 * time.Minute)
	pool.ReapIdle()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatal("borrowed child reaped", err)
	}
	lease.Release()
	pool.ReapIdle()
	if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
		t.Fatal("idle owned child not reaped", err)
	}
}
