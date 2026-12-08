//go:build skillevalscore_runtime

package skillevalscore

import (
	"context"
	"os"
	"otto/internal/skillmodel"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// ROOT ONLY: this original source regression executes actual private Git/read
// and /bin/sh command groups. The first guard precedes all fixture construction.
func TestSourceCanceledScoringKillsCommandAndNeverStartsLint(t *testing.T) {
	if os.Getenv("OTTO_SKILL_SCORE_TEST_PROCESS") != "1" {
		t.Skip("root-only actual scoring process gate; set OTTO_SKILL_SCORE_TEST_PROCESS=1 explicitly")
	}
	s, ev, it := fixture(t)
	dir := t.TempDir()
	it.WorktreePath = &dir
	var cancel atomic.Bool
	done := make(chan struct{})
	var scoreErr error
	go func() {
		_, _, e := s.ScoreIteration(context.Background(), ev, it, nil, skillmodel.DefaultScoreWeights(), nil, ptr("printf started > started; sleep 1; printf late > late"), ptr("printf lint > lint"), &cancel)
		scoreErr = e
		close(done)
	}()
	// Ensure an assertion failure still owns and joins the scorer/process group.
	defer func() {
		cancel.Store(true)
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("owned canceled scorer did not join")
		}
	}()
	deadline := time.After(10 * time.Second)
	for {
		if _, e := os.Stat(filepath.Join(dir, "started")); e == nil {
			break
		}
		select {
		case <-done:
			t.Fatal("scorer ended before starting source command", scoreErr)
		case <-deadline:
			t.Fatal("source command did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel.Store(true)
	select {
	case <-done:
		if scoreErr == nil {
			t.Fatal("canceled scoring succeeded")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("canceled scoring did not terminate command")
	}
	time.Sleep(1200 * time.Millisecond)
	for _, name := range []string{"late", "lint"} {
		if _, e := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(e) {
			t.Fatal("canceled command or lint wrote", name, e)
		}
	}
}
