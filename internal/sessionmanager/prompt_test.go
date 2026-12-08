package sessionmanager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceSubmitReadinessProbeAndPlaceholderContracts(t *testing.T) {
	cases := []struct {
		empty, settled, deadline, strict bool
		want                             *bool
	}{
		{false, true, false, true, boolPtr(true)}, {false, false, false, true, nil}, {false, false, true, true, boolPtr(true)},
		{true, false, true, true, boolPtr(false)}, {true, false, false, true, nil}, {true, false, true, false, boolPtr(true)},
	}
	for _, c := range cases {
		got := tuiReady(c.empty, c.settled, c.deadline, c.strict)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Fatalf("readiness %+v=>%v", c, got)
		}
	}
	probe := pasteProbe("\n\n  You are   reviewing\tthe skill package at /tmp/x — do it carefully and thoroughly\nmore")
	if len([]rune(probe)) != 40 || !strings.HasPrefix(probe, "You are reviewing the skill package") {
		t.Fatalf("probe=%q", probe)
	}
	if !screenShowsPaste("› [Pasted Content 2614 chars]", "unknown probe") || !screenShowsPaste("> [Pasted text #1 +38 lines]", "unknown probe") || screenShowsPaste("Ask anything", "unknown probe") {
		t.Fatal("source placeholder detection changed")
	}
}
func boolPtr(b bool) *bool { return &b }
func TestVerifiedPromptUsesActualStyledEchoAndDispatchesExactlyOnce(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	script := `stty raw -echo; printf 'READY'; dd bs=1 count=25 2>/dev/null > "$HOME/paste"; printf '\033[32mhello\033[0m fixture'; dd bs=1 count=1 2>/dev/null > "$HOME/enter"; printf 'DISPATCHED'; while IFS= read -r line; do :; done`
	s := shell(t, m, ws, script)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !m.SubmitPrompt(ctx, s.ID, "hello fixture") {
		t.Fatal("real ready/echo/dispatch prompt failed")
	}
	paste, e := os.ReadFile(filepath.Join(ws.RootPath, "paste"))
	if e != nil || string(paste) != "\x1b[200~hello fixture\x1b[201~" {
		t.Fatalf("actual paste=%q %v", paste, e)
	}
	enter, e := os.ReadFile(filepath.Join(ws.RootPath, "enter"))
	if e != nil || string(enter) != "\r" {
		t.Fatalf("actual Enter=%q %v", enter, e)
	}
}
func TestStoppedRunAfterActualPasteNeverSendsEnter(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	script := `stty raw -echo; printf 'READY'; dd bs=1 count=25 2>/dev/null > "$HOME/paste"; printf 'hello fixture'; dd bs=1 count=1 2>/dev/null > "$HOME/enter"; while IFS= read -r line; do :; done`
	s := shell(t, m, ws, script)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	guard := RunGuard(func(context.Context) bool {
		b, _ := os.ReadFile(filepath.Join(ws.RootPath, "paste"))
		return len(b) == 0
	})
	if _, submitted := m.SubmitPromptWhile(ctx, s.ID, "hello fixture", SubmitOptions{EchoWait: true}, guard); submitted {
		t.Fatal("stopped run reported submission")
	}
	input, _ := os.ReadFile(filepath.Join(ws.RootPath, "enter"))
	if len(input) != 0 {
		t.Fatalf("stopped run typed Enter=%q", input)
	}
}
