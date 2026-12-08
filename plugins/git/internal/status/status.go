// Package status implements the Git working-tree status used by Otto's daemon.
package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	untrackedCap = 5_000
	stdoutCap    = 128 * 1024 * 1024
	stderrCap    = 1024 * 1024
)

type statusRequest struct {
	Path              string `json:"path"`
	SuppressUntracked bool   `json:"suppress_untracked"`
}

type response struct {
	Branch             string       `json:"branch"`
	Upstream           *string      `json:"upstream"`
	Ahead              uint32       `json:"ahead"`
	Behind             uint32       `json:"behind"`
	Changes            []fileChange `json:"changes"`
	OpInProgress       string       `json:"op_in_progress,omitempty"`
	UntrackedTotal     uint32       `json:"untracked_total,omitempty"`
	UntrackedTruncated bool         `json:"untracked_truncated,omitempty"`
}

type fileChange struct {
	Path     string  `json:"path"`
	OrigPath *string `json:"orig_path"`
	Kind     string  `json:"kind"`
	Staged   bool    `json:"staged"`
	Unstaged bool    `json:"unstaged"`
}

// Handle reads status for a repository path authorized by the caller.
func Handle(input json.RawMessage) (any, error) {
	var req statusRequest
	if err := json.Unmarshal(input, &req); err != nil {
		return nil, fmt.Errorf("decode Git status input: %w", err)
	}
	if !filepath.IsAbs(req.Path) {
		return nil, errors.New("Git status requires an absolute repository path")
	}
	if info, err := os.Stat(req.Path); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("repo path missing: %s", req.Path)
	}

	raw, err := runStatus(req)
	if err != nil {
		return nil, err
	}
	result := parseStatus(raw, untrackedCap)
	result.OpInProgress = operation(req.Path)
	return result, nil
}

func runStatus(req statusRequest) ([]byte, error) {
	timeout := gitTimeout()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	untracked := "--untracked-files=all"
	if req.SuppressUntracked {
		untracked = "--untracked-files=no"
	}
	cmd := exec.CommandContext(ctx, "git", "status", "--porcelain=v2", "--branch", "-z", untracked, "--ignore-submodules=dirty")
	cmd.Dir = req.Path
	cmd.Env = append(cmd.Environ(),
		"GIT_CONFIG_PARAMETERS='core.fsmonitor=false' 'core.hooksPath="+os.DevNull+"' 'protocol.ext.allow=never'",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat",
		"LC_ALL=C",
	)
	configureProcessCancellation(cmd)
	cmd.WaitDelay = time.Second

	stdout := cappedBuffer{limit: stdoutCap, onLimit: cancel}
	stderr := cappedBuffer{limit: stderrCap}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if stdout.overflow {
		return nil, fmt.Errorf("git status output exceeded its %d-byte limit", stdoutCap)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("git status timed out after %s", timeout)
	}
	if err != nil {
		message := strings.TrimSpace(lossyUTF8(stderr.data.Bytes()))
		if message != "" {
			return nil, fmt.Errorf("git status: %s", message)
		}
		return nil, fmt.Errorf("git status: %w", err)
	}
	return stdout.data.Bytes(), nil
}

func gitTimeout() time.Duration {
	seconds, err := strconv.ParseUint(strings.TrimSpace(os.Getenv("OTTO_GIT_TIMEOUT_SECS")), 10, 64)
	if err != nil || seconds == 0 || seconds > uint64((1<<63-1)/time.Second) {
		return 30 * time.Second
	}
	return time.Duration(seconds) * time.Second
}

type cappedBuffer struct {
	data     bytes.Buffer
	limit    int
	overflow bool
	onLimit  func()
}

func (b *cappedBuffer) Write(data []byte) (int, error) {
	remaining := b.limit - b.data.Len()
	if len(data) > remaining && !b.overflow {
		b.overflow = true
		if b.onLimit != nil {
			b.onLimit()
		}
	}
	b.data.Write(data[:min(remaining, len(data))])
	return len(data), nil
}

func operation(root string) string {
	dir := filepath.Join(root, ".git")
	info, err := os.Stat(dir)
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return ""
		}
		data, err := os.ReadFile(dir)
		if err != nil || !utf8.Valid(data) {
			return ""
		}
		first, _, _ := strings.Cut(string(data), "\n")
		gitdir, ok := strings.CutPrefix(strings.TrimSpace(first), "gitdir:")
		gitdir = strings.TrimSpace(gitdir)
		if !ok || gitdir == "" {
			return ""
		}
		dir = gitdir
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(root, dir)
		}
	}
	for _, state := range [...]struct{ marker, name string }{
		{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"},
		{"MERGE_HEAD", "merge"}, {"CHERRY_PICK_HEAD", "cherry_pick"}, {"REVERT_HEAD", "revert"},
	} {
		if _, err := os.Stat(filepath.Join(dir, state.marker)); err == nil {
			return state.name
		}
	}
	return ""
}
