package sessionmanager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/pty"
)

func TestOwnedTurnCapabilitiesRefuseReplacementWithoutAdoptingItsState(t *testing.T) {
	m, _, _, ws := fixture(t)
	row := shell(t, m, ws, "while IFS= read -r line; do :; done")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	original, err := m.CaptureSessionRetirement(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.OwnedTurnCurrent(ctx, original); err != nil {
		t.Fatal(err)
	}
	foreign := *original
	foreign.manager = &Manager{}
	if err = m.OwnedTurnCurrent(ctx, &foreign); err == nil {
		t.Fatal("another manager adopted original capability")
	}
	h, err := m.OwnedTurnHandle(ctx, original)
	if err != nil || h != original.original {
		t.Fatal("original handle unavailable", err)
	}
	hold, err := m.HoldOwnedTurn(ctx, original)
	if err != nil || !m.EngineTurnOpen(row.ID) {
		t.Fatal("original hold unavailable", err)
	}
	hold.Close()
	marker := filepath.Join(ws.RootPath, "replacement-input")
	_, err = m.Restart(ctx, row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `while IFS= read -r line; do printf '%s\n' "$line" >> "$OWNED_MARKER"; done`}, CWD: &ws.RootPath, Env: [][2]string{{"OWNED_MARKER", marker}}})
	if err != nil {
		t.Fatal(err)
	}
	replacement := m.LiveHandle(row.ID)
	if replacement == nil || replacement == h {
		t.Fatal("actual replacement absent")
	}
	conflict := func(err error) {
		t.Helper()
		var domain core.Error
		if !errors.As(err, &domain) || domain.Kind != core.Conflict {
			t.Fatal("replacement capability accepted", err)
		}
	}
	conflict(m.OwnedTurnCurrent(ctx, original))
	if got, err := m.OwnedTurnHandle(ctx, original); got != nil {
		t.Fatal("replacement handle adopted")
	} else {
		conflict(err)
	}
	if got, err := m.OwnedActivityArtifact(ctx, original); got != nil {
		t.Fatal("replacement artifact adopted")
	} else {
		conflict(err)
	}
	if got, err := m.OwnedTreeActive(ctx, original); got {
		t.Fatal("replacement progress adopted")
	} else {
		conflict(err)
	}
	if got, err := m.HoldOwnedTurn(ctx, original); got != nil {
		t.Fatal("replacement hold adopted")
	} else {
		conflict(err)
	}
	conflict(m.RecordOwnedUserMessage(ctx, original, "old actor message"))
	if m.SubmitOwnedPrompt(ctx, original, "old original prompt") {
		t.Fatal("replacement prompt accepted")
	}
	bound := context.WithValue(ctx, ownedTurnContextKey{}, original)
	conflict(m.Input(bound, row.ID, []byte("old original input\r")))
	conflict(m.Input(bound, "another-session", []byte("wrong identity\r")))
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("replacement input marker present", err)
	}
	if replacement.HasExited() || m.LiveHandle(row.ID) != replacement || m.EngineTurnOpen(row.ID) {
		t.Fatal("old owner mutated replacement")
	}
}

func TestOwnedTurnIncompleteCapabilitiesFailClosed(t *testing.T) {
	m, _, _, _ := fixture(t)
	for _, capability := range []*SessionRetirement{nil, {}, {manager: m}} {
		if err := m.OwnedTurnCurrent(context.Background(), capability); err == nil {
			t.Fatal("incomplete capability accepted")
		}
	}
}

func TestOwnedPromptReplacementAfterOriginalPasteNeverSendsEnter(t *testing.T) {
	m, _, _, ws := fixture(t)
	// The original acknowledges a physical paste through its file, then waits
	// without echoing it. Restart therefore happens before submission completes.
	row := shell(t, m, ws, `stty raw -echo; printf READY; dd bs=1 count=25 2>/dev/null > "$HOME/owned-paste"; while IFS= read -r line; do :; done`)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	original, err := m.CaptureSessionRetirement(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- m.SubmitOwnedPrompt(ctx, original, "hello fixture") }()
	eventually(t, "actual original paste was not written", func() bool {
		data, _ := os.ReadFile(filepath.Join(ws.RootPath, "owned-paste"))
		return string(data) == "\x1b[200~hello fixture\x1b[201~"
	})
	select {
	case <-done:
		t.Fatal("submission completed without original echo")
	default:
	}
	_, err = m.Restart(ctx, row.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `stty raw -echo; printf 'hello fixture'; dd bs=1 count=1 2>/dev/null > "$HOME/replacement-enter"; printf DISPATCHED; while IFS= read -r line; do :; done`}, CWD: &ws.RootPath, Env: [][2]string{{"HOME", ws.RootPath}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case submitted := <-done:
		if submitted {
			t.Fatal("replacement echo accepted as original submission")
		}
	case <-ctx.Done():
		t.Fatal("original prompt waiter did not stop", ctx.Err())
	}
	data, err := os.ReadFile(filepath.Join(ws.RootPath, "replacement-enter"))
	if len(data) != 0 || (err != nil && !os.IsNotExist(err)) {
		t.Fatalf("old prompt sent replacement Enter: %q %v", data, err)
	}
	if replacement := m.LiveHandle(row.ID); replacement == nil || replacement.HasExited() {
		t.Fatal("replacement was lost")
	}
}
