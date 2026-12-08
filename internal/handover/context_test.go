package handover

import (
	"context"
	"os"
	"otto/internal/sessionmodel"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceContextTranscriptExactScanInvalidUTF8AndScrollbackFallback(t *testing.T) {
	home := t.TempDir()
	projects := filepath.Join(home, ".claude/projects")
	if e := os.MkdirAll(filepath.Join(projects, "-tmp-work"), 0700); e != nil {
		t.Fatal(e)
	}
	sid := "owned"
	path := filepath.Join(projects, "-tmp-work", sid+".jsonl")
	os.WriteFile(path, []byte(`{"message":{"role":"assistant","content":[{"type":"text","text":"done"},{"type":"tool_use","name":"Read","input":{}}]}}`), 0600)
	row := sessionmodel.Session{ID: "source", Provider: "claude", ProviderSessionID: &sid, CWD: "/tmp/work"}
	calls := 0
	g := NewContextGatherer([]string{"HOME=" + home}, func(_ string, lines int) []byte {
		calls++
		if lines != 600 {
			t.Fatal(lines)
		}
		return []byte("\x1b[31mterminal\x1b[0m")
	})
	v, e := g(context.Background(), row)
	if e != nil || !strings.Contains(v, "ASSISTANT: done") || !strings.Contains(v, "[tools: Read]") || calls != 0 {
		t.Fatal(v, e, calls)
	}
	row.CWD = "/different"
	v, e = g(context.Background(), row)
	if e != nil || !strings.Contains(v, "ASSISTANT: done") {
		t.Fatal(v, e)
	}
	os.WriteFile(path, []byte{0xff}, 0600)
	v, e = g(context.Background(), row)
	if e != nil || v != "terminal" || calls != 1 {
		t.Fatal(v, e, calls)
	}
	row.Provider = "codex"
	v, e = g(context.Background(), row)
	if e != nil || v != "terminal" || calls != 2 {
		t.Fatal(v, e, calls)
	}
}
func TestContextCancelledBeforeFilesystemOrScrollback(t *testing.T) {
	calls := 0
	g := NewContextGatherer([]string{}, func(string, int) []byte { calls++; return nil })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := g(ctx, sessionmodel.Session{}); e == nil || calls != 0 {
		t.Fatal(e, calls)
	}
}

func TestSourceContextRetainsRawHOMETraversalAndUnicodeCWDEncoding(t *testing.T) {
	base, physical := t.TempDir(), t.TempDir()
	if e := os.Mkdir(filepath.Join(physical, "deep"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(physical, "deep"), filepath.Join(base, "alias")); e != nil {
		t.Fatal(e)
	}
	projects := filepath.Join(physical, ".claude/projects/-work---")
	if e := os.MkdirAll(projects, 0700); e != nil {
		t.Fatal(e)
	}
	sid := "owned"
	if e := os.WriteFile(filepath.Join(projects, sid+".jsonl"), []byte(`{"message":{"role":"user","content":"raw HOME"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	g := NewContextGatherer([]string{"HOME=" + base + "/alias/.."}, func(string, int) []byte { return []byte("fallback") })
	out, e := g(context.Background(), sessionmodel.Session{Provider: "claude", ProviderSessionID: &sid, CWD: "/work/אב"})
	if e != nil || !strings.Contains(out, "USER: raw HOME") {
		t.Fatal(out, e)
	}
}
