//go:build darwin || linux

package orchestrator

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestUntrustedTrustTargetObservesCapturedHomeAndScratchWithoutIO(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "uncreated-scratch")
	runner, e := NewRunner(RunnerOptions{Binary: "never-execute-private-fixture", Home: home, ScratchRoot: root, Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	defer runner.Close()
	o := NewOrchestrator(runner)
	gotHome, gotRoot := o.UntrustedTrustTarget()
	if gotHome != home || gotRoot != root {
		t.Fatal(gotHome, gotRoot)
	}
	if _, e = os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("observer allocated scratch", e)
	}
	runner.options.ScratchRoot = ""
	gotHome, gotRoot = o.UntrustedTrustTarget()
	if gotHome != home || gotRoot != UntrustedScratchRoot() {
		t.Fatal(gotHome, gotRoot)
	}
	var absent *Orchestrator
	if h, p := absent.UntrustedTrustTarget(); h != "" || p != "" {
		t.Fatal(h, p)
	}
	if h, p := NewOrchestrator(nil).UntrustedTrustTarget(); h != "" || p != "" {
		t.Fatal(h, p)
	}
}
