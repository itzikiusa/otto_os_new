package product

import (
	"os"
	"otto/internal/sessionmanager"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceSessionCWDPassesRealPathThroughUnchanged(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "repo")
	if e := os.Mkdir(real, 0700); e != nil {
		t.Fatal(e)
	}
	if out := SessionCWD(real, filepath.Join(base, "temp")); out != real {
		t.Fatalf("real cwd changed %q", out)
	}
}
func TestSourceSessionCWDRewritesSharedTempFallbackToExistingChild(t *testing.T) {
	temp := t.TempDir()
	out := SessionCWD(temp, temp)
	if out == temp {
		t.Fatal("shared fallback unchanged")
	}
	rel, e := filepath.Rel(temp, out)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatal("not under temp")
	}
	if _, e := os.Stat(out); e != nil {
		t.Fatal("scratch not created", e)
	}
}
func TestSourceSessionCWDUsesStableSweptRoot(t *testing.T) {
	temp := t.TempDir()
	out := SessionCWD(temp, temp)
	root := filepath.Join(temp, ScratchRoot)
	if rel, e := filepath.Rel(root, out); e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatal("not stable scratch root")
	}
	if e := os.RemoveAll(out); e != nil {
		t.Fatal(e)
	}
	mine := t.TempDir()
	child, live := filepath.Join(mine, "old"), filepath.Join(mine, "live")
	for _, p := range []string{child, live} {
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	time.Sleep(20 * time.Millisecond)
	keep := map[string]struct{}{live: {}}
	SweepStaleScratch(mine, time.Hour, keep)
	if _, e := os.Stat(child); e != nil {
		t.Fatal("fresh scratch swept")
	}
	SweepStaleScratch(mine, time.Millisecond, keep)
	if _, e := os.Stat(child); !os.IsNotExist(e) {
		t.Fatal("stale scratch kept", e)
	}
	if _, e := os.Stat(live); e != nil {
		t.Fatal("live scratch swept", e)
	}
}
func TestSourceSessionCWDTwoCallsYieldDistinctDirs(t *testing.T) {
	temp := t.TempDir()
	a, b := SessionCWD(temp, temp), SessionCWD(temp, temp)
	if a == b {
		t.Fatal("scratch directories collide")
	}
}
func TestScratchCanonicalTempAndBestEffortMkdirFailure(t *testing.T) {
	temp := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(temp, alias); e != nil {
		t.Fatal(e)
	}
	out := SessionCWD(alias+"/", temp)
	if filepath.Dir(out) != filepath.Join(temp, ScratchRoot) {
		t.Fatal("canonical temp alias bypassed", out)
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if e := os.WriteFile(blocked, []byte("kept"), 0600); e != nil {
		t.Fatal(e)
	}
	out = SessionCWD(blocked, blocked)
	if filepath.Dir(out) != filepath.Join(blocked, ScratchRoot) {
		t.Fatal("source failed-mkdir desired path changed")
	}
	SweepStaleScratch(filepath.Join(t.TempDir(), "absent"), time.Second, nil)
}
func TestScratchTrustUsesActualPrivateStableClaudeRoot(t *testing.T) {
	home, temp := t.TempDir(), t.TempDir()
	trust := sessionmanager.NewTrustStore(home)
	cwd := SessionCWD(temp, temp)
	if e := TrustSessionCWD(trust, "claude", cwd, temp); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(home, ".claude.json"))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), filepath.Join(temp, ScratchRoot)) || strings.Contains(string(raw), cwd) {
		t.Fatalf("unstable trust entry %s", raw)
	}
}
