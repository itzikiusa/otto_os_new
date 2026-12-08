package aws

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestSourceCLIDebugLabelsExcludeSensitiveArguments(t *testing.T) {
	bin, env := privateCLI(t)
	runner := NewRunner(env)
	var log bytes.Buffer
	runner.logger = slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	_, err := runner.RunRaw(context.Background(), bin, []string{"argv", "get-object", "--bucket", "private-bucket", "--key", "private/secret-key", "SELECT private_sql"}, nil, DefaultTimeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := log.String()
	if !strings.Contains(text, `"svc":"argv"`) || !strings.Contains(text, `"op":"get-object"`) || !strings.Contains(text, `"status":0`) || !strings.Contains(text, `"wait_ms":`) || !strings.Contains(text, `"ms":`) {
		t.Fatal("missing source debug labels", text)
	}
	for _, secret := range []string{"private-bucket", "private/secret-key", "private_sql"} {
		if strings.Contains(text, secret) {
			t.Fatal("debug arguments leaked", text)
		}
	}
}
