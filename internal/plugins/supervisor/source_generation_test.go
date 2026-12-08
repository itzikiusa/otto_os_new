package supervisor

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The source's five remove_if_generation predicates, exercised through the real
// manager watcher with deterministic child metadata. No OS child is launched.
func TestSourcePluginOnlyOwningGenerationUnpublishes(t *testing.T) {
	for _, mode := range []string{"stale", "missing", "owner"} {
		t.Run(mode, func(t *testing.T) {
			m, _, launcher := newFixture(t, healthy)
			if _, e := m.Enable(context.Background(), "fixture"); e != nil {
				t.Fatal(e)
			}
			m.mu.Lock()
			old := m.active["fixture"]
			done := make(chan struct{})
			close(done)
			newGeneration := old.generation + 1
			fresh := &running{child: childFixture(), port: 7, generation: newGeneration, done: done}
			switch mode {
			case "stale":
				m.active["fixture"] = fresh
			case "missing":
				delete(m.active, "fixture")
				m.active["other"] = fresh
			}
			m.mu.Unlock()
			launcher.children[0].exit(errors.New("private old generation exit"))
			select {
			case <-old.done:
			case <-time.After(time.Second):
				t.Fatal("captured watcher did not join")
			}
			switch mode {
			case "stale":
				if port, ok := m.Port("fixture"); !ok || port != 7 {
					t.Fatal("stale watcher removed newer generation", port, ok)
				}
				m.mu.Lock()
				current := m.active["fixture"]
				m.mu.Unlock()
				if current != fresh {
					t.Fatal("newer map entry identity changed")
				}
				// Preserve the source's explicit generation value and final Stop predicates.
				if current.generation != newGeneration {
					t.Fatal("source newer generation value changed", current.generation, newGeneration)
				}
				if e := m.Stop("fixture"); e != nil {
					t.Fatal(e)
				}
				if _, ok := m.Port("fixture"); ok {
					t.Fatal("source stopped newer generation retained port")
				}
			case "missing":
				if _, ok := m.Port("fixture"); ok {
					t.Fatal("missing slug appeared")
				}
				if port, ok := m.Port("other"); !ok || port != 7 {
					t.Fatal("missing slug watcher removed unrelated entry", port, ok)
				}
			case "owner":
				if _, ok := m.Port("fixture"); ok {
					t.Fatal("owning generation was not removed")
				}
				m.mu.Lock()
				n := len(m.active)
				m.mu.Unlock()
				if n != 0 {
					t.Fatal("owning final entry did not empty map", n)
				}
			}
		})
	}
}
