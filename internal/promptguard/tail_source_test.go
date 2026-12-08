package promptguard

import (
	"bytes"
	"strings"
	"testing"
)

func TestSourceRollingTailCapacityAndWholeChunk(t *testing.T) {
	var tail []byte
	chunk := bytes.Repeat([]byte{'x'}, 64*1024)
	ScanChunk(&tail, chunk, []string{"please log in"}, 256)
	if len(tail) != 256 || cap(tail) > 1024 {
		t.Fatal(len(tail), cap(tail))
	}
	chunk = append([]byte("Error: Please Log In to continue\n"), bytes.Repeat([]byte{'x'}, 8000)...)
	tail = nil
	hit, ok := ScanChunk(&tail, chunk, []string{"please log in"}, 256)
	if !ok || hit != "please log in" || len(tail) != 256 {
		t.Fatal(hit, ok, len(tail))
	}
	old := strings.ToLower(string(chunk))
	old = old[len(old)-256:]
	if strings.Contains(old, "please log in") {
		t.Fatal("source pre-fix control unexpectedly detected")
	}
}
func TestSourceRollingTailSplitMultibyteAndNeedleOrder(t *testing.T) {
	var tail []byte
	needles := []string{"do you trust the files in this folder"}
	if _, ok := ScanChunk(&tail, []byte("....Do you trust the fi"), needles, 0); ok || len(tail) != 23 {
		t.Fatal(ok, len(tail))
	}
	if hit, ok := ScanChunk(&tail, []byte("les in this folder?\n"), needles, 0); !ok || hit != needles[0] {
		t.Fatal(hit, ok)
	}
	tail = nil
	if _, ok := ScanChunk(&tail, []byte(strings.Repeat("\ue0b0", 3000)), []string{"claude login"}, 64); ok || len(tail) != 64 {
		t.Fatal(ok, len(tail))
	}
	if hit, ok := ScanChunk(&tail, []byte("run `CLAUDE LOGIN`"), []string{"claude login"}, 64); !ok || hit != "claude login" {
		t.Fatal(hit, ok)
	}
	if containsASCII([]byte("abc"), "abcd", false) || !containsASCII([]byte("aab"), "ab", false) {
		t.Fatal("source contains edge")
	}
	tail = nil
	if hit, ok := ScanChunk(&tail, []byte("second first"), []string{"first", "second"}, 64); !ok || hit != "first" {
		t.Fatal(hit, ok)
	}
}
func TestSourceApprovalChunkAndExactProviderKeys(t *testing.T) {
	cases := []struct{ provider, screen, want string }{
		{"claude", "Do you trust the files in this folder?", "1\r"}, {"codex", "allow codex to work in this folder? (y/n)", "\r"}, {"agy", "trust this folder to continue", "\r"},
		{"claude", "running the test suite now…", ""}, {"claude", "the folder structure looks fine", ""}, {"shell", "do you trust the files in this folder", ""},
		{"grok", "trust the authors of this folder and allow these servers to start? [y/n]", "y\r"}, {"opencode", "do you trust the files in this folder?", "y\r"}, {"grok", "press enter to continue", "\r"},
		{"claude", "i will continue analyzing the codebase", ""},
	}
	for _, p := range []string{"claude", "codex", "agy"} {
		cases = append(cases, struct{ provider, screen, want string }{p, "press enter to continue", "\r"}, struct{ provider, screen, want string }{p, "  press any key to continue  ", "\r"})
	}
	for _, tc := range cases {
		var tail []byte
		if got := string(DetectApprovalInChunk(tc.provider, &tail, []byte(tc.screen))); got != tc.want {
			t.Fatalf("%s %q got%q want%q", tc.provider, tc.screen, got, tc.want)
		}
	}
	chunk := append([]byte("\n Do you trust the files in this folder?\n"), bytes.Repeat([]byte{' '}, 6000)...)
	var tail []byte
	if got := DetectApprovalInChunk("claude", &tail, chunk); !bytes.Equal(got, DetectApproval("claude", "do you trust the files in this folder")) {
		t.Fatal(got)
	}
	if DetectApprovalInChunk("claude", &tail, chunk) == nil || len(tail) > 1024 {
		t.Fatal(len(tail))
	}
	if DetectApprovalInChunk("shell", &tail, chunk) != nil {
		t.Fatal("shell accepted")
	}
}
