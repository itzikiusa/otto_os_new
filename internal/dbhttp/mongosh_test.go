package dbhttp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMongoshProbeFixtureProcess(t *testing.T) {
	if os.Getenv("OTTO_MONGOSH_PROBE_FIXTURE") != "1" {
		return
	}
	if os.Getenv("OTTO_MONGOSH_PROBE_WAIT") == "1" {
		time.Sleep(10 * time.Second)
	}
	os.Stdout.WriteString("  fixture-version  \nignored second line\n")
	os.Exit(0)
}
func TestMongoshProbeCachesSingleflightExpiresAndReapsTimeout(t *testing.T) {
	executable := must(os.Executable())
	now := time.Unix(100, 0)
	var calls atomic.Int32
	probe := newMongoshProbe(func(ctx context.Context) *exec.Cmd {
		calls.Add(1)
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMongoshProbeFixtureProcess$")
		cmd.Env = append(os.Environ(), "OTTO_MONGOSH_PROBE_FIXTURE=1")
		return cmd
	}, func() time.Time { return now })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			info := probe.get(context.Background())
			if !info.Available || info.Version == nil || *info.Version != "fixture-version" {
				t.Error(info)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("concurrent cold probes", calls.Load())
	}
	now = now.Add(60 * time.Second)
	_ = probe.get(context.Background())
	if calls.Load() != 2 {
		t.Fatal("probe TTL did not expire")
	}
	blocked := newMongoshProbe(func(ctx context.Context) *exec.Cmd {
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestMongoshProbeFixtureProcess$")
		cmd.Env = append(os.Environ(), "OTTO_MONGOSH_PROBE_FIXTURE=1", "OTTO_MONGOSH_PROBE_WAIT=1")
		return cmd
	}, time.Now)
	blocked.timeout = 20 * time.Millisecond
	started := time.Now()
	info := blocked.get(context.Background())
	if info.Available || info.Version != nil || time.Since(started) > time.Second {
		t.Fatal("timed-out child not reaped", info)
	}
}

func TestMongoshUnavailableVersionIsOmittedLikeSource(t *testing.T) {
	raw, e := json.Marshal(MongoshInfo{})
	ok(t, e)
	if string(raw) != `{"available":false}` {
		t.Fatal(string(raw))
	}
}
