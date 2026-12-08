package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
	"sync"
	"testing"
)

func TestMemoryUndoWindowExactInclusiveBoundaryWithPrivateClock(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	now, _ := chronotime.FromUnix(1800000000, 0)
	s.now = func() chronotime.Time { return now }
	in := DefaultNewMemory()
	in.Scope = Workspace
	in.Body = "exact expiry boundary"
	rows, err := s.Save(ctx, "ws", "u", []NewMemory{in})
	if err != nil {
		t.Fatal(err)
	}
	id := rows[0].ID
	for _, age := range []int64{UndoForgetWindowSeconds, UndoForgetWindowSeconds + 1} {
		resp, err := s.SoftForget(ctx, "ws", id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Writer.Exec(`UPDATE memories SET forgotten_at=? WHERE id=?`, now.Unix()-age, id); err != nil {
			t.Fatal(err)
		}
		_, err = s.UndoForget(ctx, "ws", resp.UndoToken)
		if (err == nil) != (age == UndoForgetWindowSeconds) {
			t.Fatal(age, err)
		}
	}
}

func TestSourceMemoryStateAndUndoPreservePriorStateActiveAndSingleUse(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	for _, initial := range []struct {
		state  string
		active bool
	}{{"suggested", true}, {"accepted", true}, {"stale", true}, {"contradicted", false}, {"suggested", false}, {"accepted", false}} {
		input := DefaultNewMemory()
		input.Scope = Workspace
		input.Body = initial.state + " " + map[bool]string{true: "on", false: "off"}[initial.active]
		rows, err := s.Save(ctx, "ws", "alice", []NewMemory{input})
		if err != nil {
			t.Fatal(err)
		}
		id := rows[0].ID
		if _, err := db.Writer.Exec(`UPDATE memories SET state=?,active=? WHERE id=?`, initial.state, initial.active, id); err != nil {
			t.Fatal(err)
		}
		first, err := s.SoftForget(ctx, "ws", id)
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := hex.DecodeString(first.UndoToken); err != nil || len(raw) != 32 {
			t.Fatal("opaque 256-bit encoded token", err)
		}
		second, err := s.SoftForget(ctx, "ws", id)
		if err != nil || first.UndoToken == second.UndoToken {
			t.Fatal(first, second, err)
		}
		if _, err := s.UndoForget(ctx, "ws", first.UndoToken); err == nil {
			t.Fatal("rotated token reused")
		}
		if _, err := s.UndoForget(ctx, "other", second.UndoToken); err == nil {
			t.Fatal("cross-workspace undo")
		}
		if _, err := s.UndoForgetID(ctx, "ws", "different-id", second.UndoToken); err == nil {
			t.Fatal("token restored wrong route row")
		}
		forgotten, err := s.Get(ctx, "ws", id)
		if err != nil || forgotten.Active || forgotten.State != "stale" || forgotten.UndoToken == nil || *forgotten.UndoToken != second.UndoToken {
			t.Fatal(forgotten, err)
		}
		wire, err := json.Marshal(forgotten)
		if err != nil || strings.Contains(string(wire), second.UndoToken) || strings.Contains(string(wire), "undo_token") {
			t.Fatal("secret undo token leaked", err)
		}
		m, err := s.UndoForget(ctx, "ws", second.UndoToken)
		if err != nil || m.State != initial.state || m.Active != initial.active || m.ForgottenAt != nil || m.UndoToken != nil {
			t.Fatal(m, initial, err)
		}
		if _, err := s.UndoForget(ctx, "ws", second.UndoToken); err == nil {
			t.Fatal("single-use token accepted twice")
		} else {
			var problem core.Error
			if !errors.As(err, &problem) || problem.Kind != core.NotFound {
				t.Fatal(err)
			}
		}
		m, err = s.Get(ctx, "ws", id)
		if err != nil || m.State != initial.state || m.Active != initial.active {
			t.Fatal("second undo promoted row", m, err)
		}
	}
	for _, state := range []string{"suggested", "accepted", "stale", "contradicted"} {
		m, err := s.SetState(ctx, "ws", "absent", state)
		if err == nil {
			t.Fatal(m)
		}
	}
	for _, state := range []string{"", "unknown", "active", "ACCEPTED"} {
		if _, err := s.SetState(ctx, "ws", "absent", state); err == nil {
			t.Fatal("invalid state accepted", state)
		} else {
			var problem core.Error
			if !errors.As(err, &problem) || problem.Kind != core.Invalid {
				t.Fatal(err)
			}
		}
	}
}

func TestSourceMemoryUndoAtomicExpiryAndLegacyFallback(t *testing.T) {
	s, db := memoryFixture(t)
	ctx := context.Background()
	input := DefaultNewMemory()
	input.Scope = Workspace
	input.Body = "atomic undo"
	rows, err := s.Save(ctx, "ws", "u", []NewMemory{input})
	if err != nil {
		t.Fatal(err)
	}
	id := rows[0].ID
	resp, err := s.SoftForget(ctx, "ws", id)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	out := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := s.UndoForget(ctx, "ws", resp.UndoToken); out <- err }()
	}
	wg.Wait()
	close(out)
	success := 0
	for err := range out {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatal("undo not atomic", success)
	}
	resp, err = s.SoftForget(ctx, "ws", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Writer.Exec(`UPDATE memories SET forgotten_at=unixepoch()-2592001 WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UndoForget(ctx, "ws", resp.UndoToken); err == nil {
		t.Fatal("expired token accepted")
	}
	if _, err := db.Writer.Exec(`UPDATE memories SET forgotten_at=unixepoch(),prev_state=NULL,prev_active=NULL WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	m, err := s.UndoForget(ctx, "ws", resp.UndoToken)
	if err != nil || m.State != "accepted" || !m.Active {
		t.Fatal(m, err)
	}
}
