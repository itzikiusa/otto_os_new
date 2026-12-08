package panicguard

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceGuardContainsPanicAndPassesValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "desktop-panic.log")
	var stderr bytes.Buffer
	l := New(Options{Path: path, Version: "fixture", Stderr: &stderr, Backtrace: func() []byte { return []byte("owned stack") }})
	v, ok := Value(l, "test", func() int { return 7 })
	if !ok || v != 7 {
		t.Fatalf("value=%d ok=%v", v, ok)
	}
	if l.Guard("test", func() { panic("boom") }) {
		t.Fatal("panic not contained")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	text := string(raw)
	for _, part := range []string{"=== panic at unix ", "vfixture", "boom", "guard_test.go:", "owned stack", "=== contained: panic in test callback (skipped)"} {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q", part)
		}
	}
	if !strings.Contains(stderr.String(), "panic: boom") {
		t.Fatal("admitted stderr hook missing")
	}
}

func TestSourceSiteRepeatsCountVaryingMessages(t *testing.T) {
	var f repeatFilter
	start := time.Unix(100, 0)
	if s := f.admit("a.rs:1", "index 0 out of bounds", start); s == nil || s.repeats != 0 || s.distinct != 0 {
		t.Fatal(s)
	}
	for i := 1; i <= 5; i++ {
		if s := f.admit("a.rs:1", fmt.Sprintf("index %d out of bounds", i%3), start.Add(time.Duration(i)*16*time.Millisecond)); s != nil {
			t.Fatal("repeat admitted")
		}
	}
	if s := f.admit("b.rs:2", "boom", start); s == nil || s.repeats != 0 {
		t.Fatal(s)
	}
	if s := f.admit("a.rs:1", "x", start.Add(RepeatWindow+time.Second)); s == nil || s.repeats != 5 || s.distinct != 3 {
		t.Fatalf("source suppression=%+v", s)
	}
}

func TestSourceRepeatBoundsAndWindow(t *testing.T) {
	var f repeatFilter
	now := time.Unix(100, 0)
	f.admit("site", "initial", now)
	for i := 0; i < 100; i++ {
		f.admit("site", fmt.Sprint(i), now.Add(time.Second))
	}
	if s := f.admit("site", "after", now.Add(RepeatWindow)); s == nil || s.repeats != 100 || s.distinct != 64 {
		t.Fatal(s)
	}
	var sites repeatFilter
	for i := 0; i < 256; i++ {
		sites.admit(fmt.Sprint(i), "x", now)
	}
	if len(sites.seen) != 256 {
		t.Fatal(len(sites.seen))
	}
	sites.admit("new", "x", now)
	if len(sites.seen) != 1 {
		t.Fatal("source distinct-site reset missing")
	}
}

func TestSourcePanicLogRotationRetainsOldestEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop-panic.log")
	first := append([]byte("=== root cause\n"), bytes.Repeat([]byte("x"), 2048)...)
	if e := os.WriteFile(path, first, 0600); e != nil {
		t.Fatal(e)
	}
	if _, rotated := rotate(path, 4096); rotated {
		t.Fatal("rotated below cap")
	}
	size, rotated := rotate(path, 1024)
	if !rotated || size != int64(len(first)) {
		t.Fatal(size, rotated)
	}
	if _, e := os.Stat(path); !os.IsNotExist(e) {
		t.Fatal("full log not moved")
	}
	got, e := os.ReadFile(path + ".1")
	if e != nil || !bytes.Equal(got, first) {
		t.Fatal("oldest entry lost", e)
	}
}

func TestLoggerUsesSourceFiveMiBCapAndBestEffortIO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop-panic.log")
	old := bytes.Repeat([]byte("z"), MaxLogBytes+1)
	if e := os.WriteFile(path, old, 0600); e != nil {
		t.Fatal(e)
	}
	l := New(Options{Path: path, Stderr: os.Stderr})
	l.Append("new\n")
	prior, e := os.ReadFile(path + ".1")
	if e != nil || !bytes.Equal(prior, old) {
		t.Fatal("full previous generation not retained", e)
	}
	got, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(got), "log rotated to desktop-panic.log.1") || !strings.HasSuffix(string(got), "new\n") {
		t.Fatal("rotation header/new entry missing", e)
	}
	var sink bytes.Buffer
	failed := New(Options{Path: t.TempDir(), Stderr: &sink, Backtrace: func() []byte { return nil }})
	if failed.Guard("io", func() { panic("fixture") }) {
		t.Fatal("IO failure lost containment")
	}
}

func samePanicSite(l *Logger, message string) { l.Guard("fixture", func() { panic(message) }) }

func TestSuppressionAvoidsRepeatedBacktraceAndStderr(t *testing.T) {
	now := time.Unix(100, 0)
	var traces int
	var stderr bytes.Buffer
	path := filepath.Join(t.TempDir(), "desktop-panic.log")
	l := New(Options{Path: path, Now: func() time.Time { return now }, Stderr: &stderr, Backtrace: func() []byte { traces++; return []byte("stack") }})
	for i := 0; i < 5; i++ {
		samePanicSite(l, fmt.Sprint(i))
	}
	if traces != 1 || strings.Count(stderr.String(), "panic:") != 1 {
		t.Fatal(traces, stderr.String())
	}
	now = now.Add(RepeatWindow + time.Second)
	samePanicSite(l, "later")
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if traces != 2 || !strings.Contains(string(raw), "4 repeat(s) at this site since the last entry (4 distinct message(s))") {
		t.Fatal(traces, string(raw))
	}
}

func TestGuardConcurrentCallbacksAndNoImplicitProfile(t *testing.T) {
	var entered atomic.Int64
	var wg sync.WaitGroup
	l := New(Options{Stderr: bytes.NewBuffer(nil), Backtrace: func() []byte { return nil }})
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); l.Guard("event", func() { entered.Add(1); panic("owned") }) }()
	}
	wg.Wait()
	if entered.Load() != 100 {
		t.Fatal(entered.Load())
	}
	if l.path != "" {
		t.Fatal("missing explicit path selected a profile")
	}
}

func TestExplicitCallbackDeferRetainsDistinctPanicSites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "desktop-panic.log")
	l := New(Options{Path: path, Stderr: bytes.NewBuffer(nil), Backtrace: func() []byte { return nil }})
	first := func() { defer l.Recover("run-event"); panic("first callback") }
	second := func() { defer l.Recover("run-event"); panic("second callback") }
	first()
	second()
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Count(string(raw), "=== panic at unix ") != 2 {
		t.Fatal("distinct callback panic sites collapsed", string(raw))
	}
}
