package sessionmanager

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// Port of manager::nested_resume_command and nested::resume_command. These are
// literal commands typed into the reopened shell; quote every interpolated byte.
func nestedResumeCommand(row sessionmodel.Session) (string, bool) {
	if row.ProviderSessionID == nil {
		return "", false
	}
	sid := *row.ProviderSessionID
	typeable := func(v string) bool { return v != "" && !strings.ContainsFunc(v, unicode.IsControl) }
	if !typeable(sid) {
		return "", false
	}
	obj := metadata(row.Meta)
	provider := stringField(obj, "nested_provider")
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
	var command string
	switch provider {
	case "claude":
		command = "claude --resume " + quote(sid)
	case "codex":
		command = "codex resume " + quote(sid)
	case "agy":
		command = "agy --conversation " + quote(sid)
	default:
		return "", false
	}
	cwd := stringField(obj, "nested_cwd")
	if cwd != row.CWD {
		// A non-string/missing nested_cwd is None in the source. An explicitly
		// empty string is Some("") and must fail the typeable-path guard.
		var rawCWD *string
		if raw, exists := obj["nested_cwd"]; exists && string(raw) != "null" {
			var parsed string
			if json.Unmarshal(raw, &parsed) == nil {
				rawCWD = &parsed
			}
		}
		if rawCWD != nil {
			if !typeable(cwd) || !strings.HasPrefix(cwd, "/") {
				return "", false
			}
			command = "cd " + quote(cwd) + " && " + command
		}
	}
	return command, true
}

func (m *Manager) typeNestedAfterPrompt(id string, h *pty.Handle, command string) {
	ctx, cancel := context.WithCancel(context.Background())
	receiver := h.Subscribe()
	m.mu.Lock()
	if m.nestedResumeClosed {
		m.mu.Unlock()
		receiver.Close()
		cancel()
		return
	}
	if m.nestedResumeJobs == nil {
		m.nestedResumeJobs = map[*pty.Handle]context.CancelFunc{}
	}
	m.nestedResumeJobs[h] = cancel
	m.nestedResumeTasks.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.nestedResumeTasks.Done()
		defer cancel()
		defer receiver.Close()
		defer func() { m.mu.Lock(); delete(m.nestedResumeJobs, h); m.mu.Unlock() }()
		ready, stop := context.WithTimeout(ctx, 2*time.Second)
		_, _ = receiver.Recv(ready)
		stop()
		settle := time.NewTimer(400 * time.Millisecond)
		defer settle.Stop()
		select {
		case <-settle.C:
		case <-ctx.Done():
			return
		}
		// Preserve captured-handle delivery: a delayed command can never reach a
		// replacement process that inherited the same Otto session ID.
		if m.LiveHandle(id) != h || ctx.Err() != nil {
			return
		}
		_ = h.WriteAsync(ctx, []byte(command+"\n"), InputWriteTimeout)
	}()
}

func (m *Manager) closeNestedResumes() {
	m.mu.Lock()
	m.nestedResumeClosed = true
	for _, cancel := range m.nestedResumeJobs {
		cancel()
	}
	m.mu.Unlock()
	m.nestedResumeTasks.Wait()
}
