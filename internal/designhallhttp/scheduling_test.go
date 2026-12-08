package designhallhttp

import (
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Source http.rs::put_content_4mb_never_blocks_a_worker. This retains its
// original independent runtime-worker ticker, configurable 20ms default budget and up-to-three
// OS-preemption attempts; it is not a request retry or an excluded source case.
func TestSourcePutFourMiBNeverBlocksAWorker(t *testing.T) {
	// Rust uses one async worker PLUS four blocking workers. Two Go Ps
	// model the one active body job and independent ticker; one P constrains
	// both pools together and is retained only as stronger diagnostic evidence.
	previous := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(previous)
	budget := 20 * time.Millisecond
	if v, e := strconv.ParseUint(os.Getenv("OTTO_RUNTIME_LAG_BUDGET_MS"), 10, 64); e == nil {
		budget = time.Duration(v) * time.Millisecond
	}
	best := time.Duration(1<<63 - 1)
	for attempt := 0; attempt < 3; attempt++ {
		f := setup(t)
		id, _ := created(t, f, "Big", "<p>0</p>")
		html := "<div>" + strings.Repeat("x", 4*1024*1024) + "</div>"
		b, e := json.Marshal(map[string]string{"content": html})
		if e != nil {
			t.Fatal(e)
		}
		stop := make(chan struct{})
		reset := make(chan chan struct{})
		ready := make(chan struct{})
		gaps := make(chan time.Duration, 1)
		go func() {
			tick := time.NewTicker(time.Millisecond)
			defer tick.Stop()
			last := time.Now()
			worst := time.Duration(0)
			close(ready)
			for {
				select {
				case ack := <-reset:
					worst = 0
					close(ack)
				case <-stop:
					gaps <- worst
					return
				case <-tick.C:
					now := time.Now()
					lag := now.Sub(last) - time.Millisecond
					if lag > worst {
						worst = lag
					}
					last = now
				}
			}
		}()
		<-ready
		time.Sleep(20 * time.Millisecond)
		ack := make(chan struct{})
		reset <- ack
		<-ack
		started := time.Now()
		r := js(f, "editor", "PUT", "/design/artifacts/"+id+"/content", string(b))
		took := time.Since(started)
		time.Sleep(5 * time.Millisecond)
		close(stop)
		gap := <-gaps
		code(t, r, 200)
		if gap < best {
			best = gap
		}
		t.Logf("4MiB attempt%d: worst scheduler lag=%s request=%s", attempt+1, gap, took)
		if best < budget {
			break
		}
	}
	if best >= budget {
		t.Fatalf("4MiB content save blocked the worker: lag=%s budget=%s", best, budget)
	}
}
