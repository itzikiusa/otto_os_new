package orchestrator

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
)

var sourceHits = struct {
	sync.Mutex
	byAnchor map[string]uint64
}{byAnchor: map[string]uint64{}}

func sourceAssert(t *testing.T, anchor string, condition bool) {
	t.Helper()
	if !condition {
		t.Fatalf("source assertion %s failed", anchor)
	}
	sourceHits.Lock()
	sourceHits.byAnchor[anchor]++
	sourceHits.Unlock()
}
func sameOptional(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func TestMain(m *testing.M) {
	code := m.Run()
	if path := os.Getenv("OTTO_ORCHESTRATOR_ASSERTION_PROOF"); path != "" && os.Getenv("OTTO_ORCH_FIXTURE") != "1" {
		sourceHits.Lock()
		payload, e := json.MarshalIndent(struct {
			ExitCode int               `json:"exit_code"`
			Hits     map[string]uint64 `json:"successful_assertion_hits"`
		}{code, sourceHits.byAnchor}, "", "  ")
		sourceHits.Unlock()
		if e == nil {
			e = os.WriteFile(path, append(payload, '\n'), 0600)
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, "write owned source assertion proof:", e)
			if code == 0 {
				code = 2
			}
		}
	}
	os.Exit(code)
}
