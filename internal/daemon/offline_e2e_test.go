package daemon

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOfflineE2EDaemonOrchestratorCapturesExplicitFlag(t *testing.T) {
	home := t.TempDir()
	flag := " TRUE "
	options := BootOptions{Home: func() (string, bool) { return home, true }}
	options.ProviderHost.LookupEnv = func(key string) (string, bool) {
		if key == "OTTO_E2E" {
			return flag, true
		}
		return "", false
	}
	r, e := composeOrchestrator(context.Background(), options)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	flag = "0"
	reply, e := r.orchestrator.RunAgent(context.Background(), "OTTO_TASK: canvas_assist", home, nil, time.Second)
	if e != nil || !strings.Contains(reply, "```mermaid") {
		t.Fatal("captured flag lost", reply, e)
	}
}
