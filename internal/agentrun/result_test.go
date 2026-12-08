package agentrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceResultPartialFileRetainedAndEmptyVerdictConsumed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "findings.json")
	valid := func(s string) bool { return s == "[]" }
	for _, s := range []string{"", "[", `[{"body":`} {
		if e := os.WriteFile(path, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
		if _, ok := TakeResultFile(path, valid); ok {
			t.Fatalf("accepted partial %q", s)
		}
		if _, e := os.Stat(path); e != nil {
			t.Fatalf("lost incomplete writer destination: %v", e)
		}
	}
	if e := os.WriteFile(path, []byte("[]"), 0600); e != nil {
		t.Fatal(e)
	}
	if got, ok := TakeResultFile(path, valid); !ok || got != "[]" {
		t.Fatalf("%q %v", got, ok)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatalf("adopted result remains: %v", e)
	}
}
func TestSourceResultDefaultValidatesStructuredWrappedJSON(t *testing.T) {
	for _, s := range []string{`{"status":"done"}`, "```json\n{\"status\":\"done\",\"summary\":\"x\"}\n```", "Done. Result:\n{\"status\":\"blocked\"}\nThanks", "[1, 2]"} {
		if !ResultTextValid(s, nil) {
			t.Fatalf("rejected complete %q", s)
		}
	}
	for _, s := range []string{"", "  ", `{"status":`, "```json\n{\"status\":\"do", "plain prose", `{"x":"\ud800"}`, `{"x":1e999}`} {
		if ResultTextValid(s, nil) {
			t.Fatalf("accepted incomplete/invalid %q", s)
		}
	}
	if ResultTextValid(strings.Repeat("{", 8)+`{"done":true}`, nil) {
		t.Fatal("searched beyond source eight openers")
	}
	if !ResultTextValid("raw final", func(s string) bool { return s == "raw final" }) {
		t.Fatal("caller validation ignored")
	}
	if ResultTextValid("  ", func(string) bool { return true }) {
		t.Fatal("blank bypassed validation")
	}
}
func TestSourceResultDeadlineAndStuckNeverDiscardHeldResult(t *testing.T) {
	waiting := 120 * time.Second
	for _, idle := range []time.Duration{3 * time.Second, 119 * time.Second} {
		if DeadlineFires(idle, waiting, false) {
			t.Fatal(idle)
		}
	}
	for _, idle := range []time.Duration{waiting, time.Duration(1<<63 - 1), 600 * time.Second} {
		if !DeadlineFires(idle, waiting, false) {
			t.Fatal(idle)
		}
		if DeadlineFires(idle, waiting, true) {
			t.Fatal("held artifact timed out")
		}
	}
	if !StuckFires(900*time.Second, 900*time.Second, false) || StuckFires(899*time.Second, 900*time.Second, false) || StuckFires(10000*time.Second, 900*time.Second, true) {
		t.Fatal("stuck boundary mismatch")
	}
	for _, r := range []FailReason{Stuck, Timeout, Exited, SessionGone, CreateFailed, Superseded} {
		if RetireAfterFinalFailure(r) {
			t.Fatal(r)
		}
	}
	if !RetireAfterFinalFailure(Stopped) || string(Superseded) != "superseded" {
		t.Fatal("manual stop/failure spelling")
	}
}

func TestSourceResultDefaultPartialFileAndEndedOutcome(t *testing.T) {
	path := filepath.Join(t.TempDir(), "turn.json")
	sid := "source-session"
	if out := endedOutcome(path, nil, sid, Exited); out.Reason != Exited {
		t.Fatal(out)
	}
	if e := os.WriteFile(path, []byte(`{"status":`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, ok := TakeResultFile(path, nil); ok {
		t.Fatal("default accepted partial")
	}
	if out := endedOutcome(path, nil, sid, SessionGone); out.Reason != SessionGone {
		t.Fatal(out)
	}
	if _, e := os.Stat(path); e != nil {
		t.Fatal("partial removed", e)
	}
	if e := os.WriteFile(path, []byte(`{"status":"done"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if got, ok := TakeResultFile(path, nil); !ok || got != `{"status":"done"}` {
		t.Fatal(got, ok)
	}
	if e := os.WriteFile(path, []byte("[]"), 0600); e != nil {
		t.Fatal(e)
	}
	out := endedOutcome(path, nil, sid, Exited)
	if out.Errored() || out.Raw == nil || *out.Raw != "[]" || out.SessionID == nil || *out.SessionID != sid {
		t.Fatal(out)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("adopted result remains")
	}
}
