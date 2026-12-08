package lsp

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestProcessStderrPreservesDebugLanguageAndAllBoundedFragments(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	long := strings.Repeat("x", 9000)
	drainStderr(context.Background(), strings.NewReader("first\r\n"+long+"\nlast"), logger, "go")
	text := output.String()
	if !strings.Contains(text, `"lang":"go"`) || !strings.Contains(text, `"line":"first"`) || !strings.Contains(text, `"line":"last"`) || strings.Count(text, "x") != 9000 {
		t.Fatal("source stderr diagnostics lost", text)
	}
}
