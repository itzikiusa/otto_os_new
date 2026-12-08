package monitor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestSourceMonitorForwardPoolBoundedStableResidentSet(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer server.Close()
	port, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(server.URL, "http://"), ":")[1])
	k, o := monitorForwardFixture(t, port)
	const cap = 8
	pool := NewForwardPoolWithCap(cap, o)
	t.Cleanup(pool.Close)
	zero := NewForwardPoolWithCap(0, o)
	t.Cleanup(zero.Close)
	if pool.Cap() != cap || zero.Cap() != 1 {
		t.Fatal("cap floor")
	}
	probes := []Probe{{Name: "health", Path: "/health", TimeoutMS: 3000}}
	targets := make([]ScrapeTarget, 40)
	for i := range targets {
		targets[i] = ScrapeTarget{Namespace: "shop", Pod: fmt.Sprintf("web-%03d", i), Port: 9000}
	}
	for cycle := 0; cycle < 3; cycle++ {
		pool.BeginCycle()
		before := pool.Spawned()
		for first := 0; first < len(targets); first += 4 {
			var wg sync.WaitGroup
			for _, target := range targets[first:min(first+4, len(targets))] {
				wg.Add(1)
				go func() {
					defer wg.Done()
					out, e := pool.Fetch(context.Background(), k, target, probes)
					if e != nil || len(out) != 1 || out[0].Err != nil || out[0].Result.Status != 200 {
						t.Error(out, e)
					}
				}()
			}
			wg.Wait()
		}
		want := uint64(len(targets))
		if cycle > 0 {
			want -= cap
		}
		if pool.Len() > cap || pool.Spawned()-before != want {
			t.Fatal(cycle, pool.Len(), pool.Spawned()-before, want)
		}
	}
	if pool.Overflowed() != 3*(40-cap) {
		t.Fatal(pool.Overflowed())
	}
	// Zero age deterministically expires all idle children, without sleeping.
	if reaped := pool.ReapIdle(0); reaped != cap || !pool.IsEmpty() {
		t.Fatal(reaped, pool.Len())
	}
}
func TestSourceMonitorForwardPoolRetainBrokenAndCloseJoin(t *testing.T) {
	entered := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blocked" {
			entered <- struct{}{}
			<-r.Context().Done()
			return
		}
		io.WriteString(w, "ok")
	}))
	defer server.Close()
	port, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(server.URL, "http://"), ":")[1])
	k, o := monitorForwardFixture(t, port)
	pool := NewForwardPoolWithCap(2, o)
	t.Cleanup(pool.Close)
	target := ScrapeTarget{Namespace: "n", Pod: "a", Port: 9000}
	probes := []Probe{{Name: "health", Path: "/health", TimeoutMS: 3000}}
	pool.BeginCycle()
	if out, e := pool.Fetch(context.Background(), k, target, probes); e != nil || out[0].Err != nil {
		t.Fatal(out, e)
	}
	pool.Retain(func(ns, pod string, port uint16) bool { return false })
	if !pool.IsEmpty() {
		t.Fatal(pool.Len())
	}
	// A checked-out child is not idle-reaped; shutdown cancels and joins the
	// active private HTTP request rather than merely dropping the process map.
	done := make(chan error, 1)
	go func() {
		_, e := pool.Fetch(context.Background(), k, target, []Probe{{Name: "blocked", Path: "/blocked", TimeoutMS: 30000}})
		done <- e
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request not entered")
	}
	if pool.ReapIdle(0) != 0 {
		t.Fatal("busy forward reaped")
	}
	pool.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close returned before active fetch joined")
	}
	if !pool.IsEmpty() {
		t.Fatal(pool.Len())
	}
	if _, e := pool.Fetch(context.Background(), k, target, probes); e == nil {
		t.Fatal("closed pool admitted fetch")
	}
	// Every failed send retires a broken resident. A successful response body
	// read is not required by the source connection-failure predicate.
	down := NewForwardPoolWithCap(1, o)
	t.Cleanup(down.Close)
	server.Close()
	out, e := down.Fetch(context.Background(), k, target, probes)
	if e != nil || out[0].Err == nil || !down.IsEmpty() {
		t.Fatal(out, e, down.Len())
	}
}

func TestSourceMonitorConcurrentSameTargetSpawnRetiresReplacedChild(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer server.Close()
	port, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(server.URL, "http://"), ":")[1])
	k, o := monitorForwardFixture(t, port)
	gate := t.TempDir()
	o.Environment = append(o.Environment, "OTTO_MONITOR_FORWARD_READY_GATE="+gate)
	pool := NewForwardPoolWithCap(2, o)
	t.Cleanup(pool.Close)
	// Only PIDs created by the private reexec fixture are considered here.
	pids := []int{}
	t.Cleanup(func() {
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = pool.Fetch(context.Background(), k, ScrapeTarget{Namespace: "n", Pod: "same", Port: 9000}, []Probe{{Name: "health", Path: "/health", TimeoutMS: 3000}})
		}()
	}
	limit := time.Now().Add(3 * time.Second)
	for {
		entries, _ := os.ReadDir(gate)
		if len(entries) == 2 {
			for _, e := range entries {
				pid, err := strconv.Atoi(e.Name())
				if err != nil {
					t.Fatal(err)
				}
				pids = append(pids, pid)
			}
			break
		}
		if time.Now().After(limit) {
			t.Fatal("two pending private children did not start")
		}
		time.Sleep(time.Millisecond)
	}
	if e := os.WriteFile(filepath.Join(gate, "ready"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	wg.Wait()
	live := 0
	for _, pid := range pids {
		if e := syscall.Kill(pid, 0); e == nil {
			live++
		}
	}
	if live != 1 {
		t.Errorf("source replacement must retire old child before pool shutdown: alive=%d", live)
	}
	pool.Close()
	for _, pid := range pids {
		if e := syscall.Kill(pid, 0); e == nil {
			t.Errorf("source HashMap insertion replacement left owned child %d alive", pid)
		}
	}
}

func TestSourceMonitorForwardPoolCallerLifetimeAndPreviousEpochEviction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer server.Close()
	port, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(server.URL, "http://"), ":")[1])
	k, o := monitorForwardFixture(t, port)
	pool := NewForwardPoolWithCap(1, o)
	t.Cleanup(pool.Close)
	target := ScrapeTarget{Namespace: "n", Pod: "a", Port: 9000}
	probes := []Probe{{Name: "health", Path: "/health", TimeoutMS: 3000}}
	request, cancel := context.WithCancel(context.Background())
	pool.BeginCycle()
	out, e := pool.Fetch(request, k, target, probes)
	cancel()
	if e != nil || out[0].Err != nil {
		t.Fatal(out, e)
	}
	out, e = pool.Fetch(context.Background(), k, target, probes)
	if e != nil || out[0].Err != nil || pool.Spawned() != 1 {
		t.Fatal("caller cancellation killed pooled child", out, e, pool.Spawned())
	}
	pool.BeginCycle()
	target.Pod = "new"
	out, e = pool.Fetch(context.Background(), k, target, probes)
	if e != nil || out[0].Err != nil || pool.Spawned() != 2 || pool.Overflowed() != 0 || pool.Len() != 1 {
		t.Fatal("previous epoch idle eviction", out, e, pool.Spawned(), pool.Overflowed(), pool.Len())
	}
}
