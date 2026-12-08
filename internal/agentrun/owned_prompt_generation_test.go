package agentrun

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"otto/internal/pty"
)

func TestOwnedReadyReplacementNeverReceivesOriginalPrompt(t *testing.T) {
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	marker := filepath.Join(f.home, "replacement-input")
	var replacement *pty.Handle
	var callbackErr error
	request := f.request("original private owner prompt must not reach replacement HANG")
	request.OnReady = func(id string) {
		_, callbackErr = f.manager.Restart(ctx, id, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'replacement ready\n'; while IFS= read -r line; do printf '%s\n' \"$line\" >> \"$HOME/replacement-input\"; done"}, CWD: &f.ws.RootPath, Env: [][2]string{{"HOME", f.home}}})
		replacement = f.manager.LiveHandle(id)
	}
	_, err := f.service.RunOwnedChatTurn(ctx, f.ws, f.user, request)
	if callbackErr != nil || replacement == nil {
		t.Fatal("actual replacement failed", callbackErr)
	}
	if err == nil {
		t.Error("old owned turn succeeded after replacement")
	}
	if data, readErr := os.ReadFile(marker); readErr == nil {
		t.Errorf("replacement received %d bytes of original private prompt", len(data))
	} else if !os.IsNotExist(readErr) {
		t.Fatal(readErr)
	}
	if replacement.HasExited() {
		t.Error("old owned turn cleanup killed replacement")
	}
}

func TestOwnedPromptAcceptedReplacementCannotPublishItsReplyAsOriginal(t *testing.T) {
	f := newManagedFixture(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	path := filepath.Join(f.ws.RootPath, "owned-turn-result.txt")
	var callbackErr error
	var replacement *pty.Handle
	var sessionID string
	request := f.request("HANG original result owner")
	request.OnReady = func(id string) { sessionID = id }
	options := TurnOptions{DoneFile: &path, retireOnError: true, joinOnDeadline: true}
	options.OnPhase = func(phase Phase) {
		if phase.Kind != PhasePromptAccepted {
			return
		}
		_, callbackErr = f.manager.Restart(ctx, sessionID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "while IFS= read -r line; do :; done"}, CWD: &f.ws.RootPath, Env: [][2]string{{"HOME", f.home}}})
		if callbackErr == nil {
			callbackErr = os.WriteFile(path, []byte("replacement generation reply"), 0600)
		}
		replacement = f.manager.LiveHandle(sessionID)
	}
	result, err := f.service.RunSessionTurnWith(ctx, f.ws, f.user, request, options)
	if callbackErr != nil || replacement == nil {
		t.Fatal("actual replacement phase failed", callbackErr)
	}
	if err == nil || result.Reply != "" {
		t.Errorf("original turn accepted replacement completion: reply=%q error=%v", result.Reply, err)
	}
	if replacement.HasExited() {
		t.Error("old turn completion cleanup killed replacement")
	}
}
