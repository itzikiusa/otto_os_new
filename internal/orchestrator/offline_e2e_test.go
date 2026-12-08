//go:build darwin || linux

package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOfflineE2ECapturedServiceDoesNotSpawnOrCreateUntrustedScratch(t *testing.T) {
	root := t.TempDir()
	r, e := NewRunner(RunnerOptions{Binary: filepath.Join(root, "never-execute"), Home: root, Lifecycle: context.Background(), OfflineE2E: true, ScratchRoot: filepath.Join(root, "scratch")})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	o := NewOrchestrator(r)
	for _, untrusted := range []bool{false, true} {
		var reply string
		if untrusted {
			reply, e = o.RunAgentUntrusted(context.Background(), "OTTO_TASK: canvas_assist", nil, time.Second)
		} else {
			reply, e = o.RunAgent(context.Background(), "OTTO_TASK: discovery_chat", root, nil, time.Second)
		}
		if e != nil || !strings.Contains(reply, "```") {
			t.Fatal(reply, e)
		}
	}
	if _, e := os.Stat(filepath.Join(root, "scratch")); !os.IsNotExist(e) {
		t.Fatal("offline created sandbox scratch", e)
	}
	r.Close()
	if _, e := o.RunAgent(context.Background(), "no sentinel", root, nil, time.Second); e == nil {
		t.Fatal("closed offline service accepted")
	}
}
