//go:build darwin || linux

package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

func TestParityFastExitPersistsOwnFlushedRollout(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	cwd, err := filepath.EvalSymlinks(ws.RootPath)
	if err != nil {
		t.Fatal(err)
	}
	sid := "d18686aa-809b-4e56-90ff-6e533408b559"
	path := filepath.Join(root, "rollout-fast-exit-"+sid+".jsonl")
	header, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": cwd, "session_id": sid, "originator": "codex-tui", "thread_source": "user"}})
	message, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message", "message": "fast exit private prompt"}})
	contents := string(header) + "\n" + string(message) + "\n"
	provider := "codex"
	row, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{
		Program: "/bin/sh", Args: []string{"-c", "IFS= read -r line; printf '%s' \"$PARITY_ROLLOUT_CONTENT\" > \"$PARITY_ROLLOUT_PATH\""}, CWD: &ws.RootPath,
		Env: [][2]string{{"PARITY_ROLLOUT_CONTENT", contents}, {"PARITY_ROLLOUT_PATH", path}},
	})
	if err != nil {
		t.Fatal(err)
	}
	handle := m.LiveHandle(row.ID)
	if err := m.Input(context.Background(), row.ID, []byte("fast exit private prompt\r")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := handle.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("fixture did not flush its own rollout", err)
	}
	parityWaitCaptured(t, repo, row.ID, sid)
}

func TestParityCaptureRolloutFIFOIsRejectedWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout-fixture.jsonl")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan bool, 1)
	go func() { _, ok := readCaptureRollout(path, "/private/fixture"); result <- ok }()
	select {
	case ok := <-result:
		if ok {
			t.Fatal("FIFO became a rollout candidate")
		}
	case <-time.After(300 * time.Millisecond):
		// Unblock the current buggy reader before failing. No goroutine or FIFO
		// survives this regression, and package cleanup remains able to finish.
		fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0600)
		if err != nil {
			t.Fatal("release blocked FIFO reader", err)
		}
		if err := syscall.Close(fd); err != nil {
			t.Fatal(err)
		}
		select {
		case <-result:
		case <-time.After(2 * time.Second):
			t.Fatal("FIFO reader failed to join after writer release")
		}
		t.Fatal("capture opened a FIFO synchronously; claim/lifecycle locks and shutdown can block indefinitely")
	}
}
