package sessionmanager

import (
	"encoding/json"
	"testing"

	"otto/internal/sessionmodel"
)

func TestParityNestedResumeCommandsPreserveSourceProvidersQuotingAndCWDGuards(t *testing.T) {
	for _, tc := range []struct {
		name, provider, sid string
		cwd                 any
		want                string
		ok                  bool
	}{
		{"claude", "claude", "session-id", nil, "claude --resume 'session-id'", true},
		{"codex", "codex", "session-id", nil, "codex resume 'session-id'", true},
		{"agy", "agy", "session-id", nil, "agy --conversation 'session-id'", true},
		{"quote", "claude", "it's private", "/private/it's folder", "cd '/private/it'\\''s folder' && claude --resume 'it'\\''s private'", true},
		{"same cwd", "codex", "session-id", "/private/original", "codex resume 'session-id'", true},
		{"nonstring cwd", "claude", "session-id", 123, "claude --resume 'session-id'", true},
		{"unknown", "shell", "session-id", nil, "", false},
		{"empty id", "claude", "", nil, "", false},
		{"id control", "claude", "private\ncommand", nil, "", false},
		{"id unicode control", "claude", "private\u0085command", nil, "", false},
		{"relative cwd", "claude", "session-id", "relative/path", "", false},
		{"empty cwd", "claude", "session-id", "", "", false},
		{"cwd control", "claude", "session-id", "/private/line\ncommand", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"nested_provider": tc.provider, "nested_cwd": tc.cwd})
			row := sessionmodel.Session{ProviderSessionID: &tc.sid, CWD: "/private/original", Meta: raw}
			got, ok := nestedResumeCommand(row)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("command=%q,%v want=%q,%v", got, ok, tc.want, tc.ok)
			}
		})
	}
	if cmd, ok := nestedResumeCommand(sessionmodel.Session{Meta: []byte(`{"nested_provider":"claude"}`)}); ok || cmd != "" {
		t.Fatal("missing provider ID produced command")
	}
}
