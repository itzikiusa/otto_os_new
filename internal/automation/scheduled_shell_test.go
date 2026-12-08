//go:build darwin || linux

package automation

import (
	"bytes"
	"otto/internal/agentrun"
	"strings"
	"testing"
)

func TestScheduledSourceBoundedPipeCaptureAndShellReportPure(t *testing.T) {
	output := drain(bytes.NewReader(bytes.Repeat([]byte{'x'}, streamBytes+100)))
	if output.err != nil || len(output.bytes) > streamBytes+256 || !strings.HasSuffix(string(output.bytes), "\n[100 bytes omitted]\n") {
		t.Fatal(len(output.bytes), output.err)
	}
	code := 0
	report := shellReport("My Shell Task", "echo hello", shellOutput{Code: &code, Success: true, Stdout: []byte("hello\n"), Stderr: []byte("diagnostic\n")})
	for _, part := range []string{"My Shell Task", "echo hello", "hello", "---", "diagnostic"} {
		if !strings.Contains(report, part) {
			t.Fatal(report)
		}
	}
}
func TestScheduledSourceReportWatcherNoneRequiresEmbeddedJSON(t *testing.T) {
	if agentrun.ResultTextValid("# Plain Markdown\n\ncompleted", nil) {
		t.Fatal("source default incorrectly accepts plain Markdown")
	}
	if !agentrun.ResultTextValid("# Report\n\ncompleted\n---\n\nDetails: []", nil) {
		t.Fatal("source embedded complete JSON rejected")
	}
}
