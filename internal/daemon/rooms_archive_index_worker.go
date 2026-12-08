package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"otto/internal/rooms/session/recap"
	"otto/internal/spa"
)

const (
	envRoomsArchiveIndex   = "OTTO_ENABLE_INSTALLED_ROOMS_ARCHIVE_INDEX"
	roomsArchiveVersion    = "v0.9.5-rc.19"
	roomsArchiveWorkerSHA  = "9e11bfc1b529684e2c7f875a50bb491dd75316b2ade84d9524c5b10243ae0b8f"
	roomsArchiveFrameLimit = 2 * 1024 * 1024
	roomsArchiveTimeLimit  = 350 * time.Millisecond
)

func installedRoomsArchiveIndex(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir string) recap.JournalProjector {
	if packages == nil || lookup == nil || !filepath.IsAbs(tempDir) {
		return nil
	}
	if enabled, _ := lookup(envRoomsArchiveIndex); enabled != "1" {
		return nil
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, input recap.JournalInput) (recap.JournalCandidate, bool) {
		if ctx.Err() != nil {
			return recap.JournalCandidate{}, false
		}
		select {
		case permit <- struct{}{}:
			defer func() { <-permit }()
		default:
			return recap.JournalCandidate{}, false
		}
		ctx, cancel := context.WithTimeout(ctx, roomsArchiveTimeLimit)
		defer cancel()
		selected, ok := packages.ResolveActive("rooms")
		if !ok || ctx.Err() != nil || selected.Version != roomsArchiveVersion || selected.Worker.SHA256 != roomsArchiveWorkerSHA {
			return recap.JournalCandidate{}, false
		}
		result, ok := runRoomsArchiveIndex(ctx, tempDir, selected.Worker, input)
		if !ok {
			return recap.JournalCandidate{}, false
		}
		current, ok := packages.ResolveActive("rooms")
		return result, ok && current == selected && ctx.Err() == nil
	}
}

func runRoomsArchiveIndex(ctx context.Context, tempDir string, worker spa.VerifiedFirstPartyWorker, input recap.JournalInput) (recap.JournalCandidate, bool) {
	frame, err := json.Marshal(map[string]any{"version": 1, "input": map[string]any{
		"kind": "archive_index", "journal": input,
	}})
	if err != nil || len(frame)+1 > roomsArchiveFrameLimit {
		return recap.JournalCandidate{}, false
	}
	dir, err := os.MkdirTemp(tempDir, "otto-rooms-index-")
	if err != nil {
		return recap.JournalCandidate{}, false
	}
	defer os.RemoveAll(dir)
	program := filepath.Join(dir, "worker")
	if err := copyVerifiedSavedPlanner(worker, program); err != nil || ctx.Err() != nil {
		return recap.JournalCandidate{}, false
	}
	cmd := exec.CommandContext(ctx, program)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LANG=C", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	var out roomsIndexReply
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	cmd.WaitDelay = 50 * time.Millisecond
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return recap.JournalCandidate{}, false
	}
	line := out.Bytes()
	if !bytes.HasSuffix(line, []byte{'\n'}) || bytes.ContainsAny(line[:len(line)-1], "\r\n") {
		return recap.JournalCandidate{}, false
	}
	var reply struct {
		Version int                     `json:"version"`
		Output  *recap.JournalCandidate `json:"output"`
		Error   string                  `json:"error"`
	}
	if json.Unmarshal(line, &reply) != nil || reply.Version != 1 || reply.Error != "" || reply.Output == nil {
		return recap.JournalCandidate{}, false
	}
	return *reply.Output, true
}

type roomsIndexReply struct{ bytes.Buffer }

func (b *roomsIndexReply) Write(p []byte) (int, error) {
	if len(p) > roomsArchiveFrameLimit-b.Len() {
		return 0, errors.New("Rooms index worker reply exceeds bound")
	}
	return b.Buffer.Write(p)
}
