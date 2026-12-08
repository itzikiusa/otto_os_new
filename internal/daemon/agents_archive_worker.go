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

	"otto/internal/spa"
	"otto/internal/transcript"
)

const agentsArchiveWorkerTimeout = 250 * time.Millisecond

func installedAgentsArchivePlanner(life context.Context, packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), root string) transcript.ArchivePlanner {
	enabled, _ := lookup("OTTO_ENABLE_AGENTS_ARCHIVE_WORKER")
	if enabled != "1" || packages == nil || !filepath.IsAbs(root) {
		return nil
	}
	active := make(chan struct{}, 1)
	return func(ctx context.Context, input transcript.ArchivePageInput) (transcript.ArchivePagePlan, bool) {
		if ctx.Err() != nil || life.Err() != nil {
			return transcript.ArchivePagePlan{}, false
		}
		select {
		case active <- struct{}{}:
		default:
			return transcript.ArchivePagePlan{}, false
		}

		attempt, cancel := context.WithTimeout(ctx, agentsArchiveWorkerTimeout)
		stop := context.AfterFunc(life, cancel)
		defer stop()
		defer cancel()
		result := make(chan *transcript.ArchivePagePlan, 1)
		go func() {
			planned := runAgentsArchiveWorker(attempt, packages, root, input)
			<-active
			result <- planned
		}()
		select {
		case <-attempt.Done():
		case plan := <-result:
			if plan != nil && attempt.Err() == nil {
				return *plan, true
			}
		}
		return transcript.ArchivePagePlan{}, false
	}
}

func runAgentsArchiveWorker(ctx context.Context, packages *spa.FirstPartyPluginUI, root string, input transcript.ArchivePageInput) *transcript.ArchivePagePlan {
	frame, err := json.Marshal(struct {
		Version int                         `json:"version"`
		Input   transcript.ArchivePageInput `json:"input"`
	}{Version: 1, Input: input})
	if err != nil || ctx.Err() != nil {
		return nil
	}
	dir, err := os.MkdirTemp(root, "otto-agents-archive-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	binary := filepath.Join(dir, "worker")
	if !packages.MaterializeAgentsArchiveWorker(binary) || ctx.Err() != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, binary)
	cmd.Dir, cmd.Env = dir, []string{}
	cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	var out agentsArchiveWorkerOutput
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return nil
	}
	wire := out.Bytes()
	if !bytes.HasSuffix(wire, []byte("\n")) || bytes.ContainsAny(wire[:len(wire)-1], "\r\n") {
		return nil
	}
	var reply struct {
		Version int                         `json:"version"`
		Output  *transcript.ArchivePagePlan `json:"output"`
		Error   string                      `json:"error"`
	}
	if json.Unmarshal(wire, &reply) != nil || reply.Version != 1 || reply.Error != "" {
		return nil
	}
	return reply.Output
}

type agentsArchiveWorkerOutput struct{ bytes.Buffer }

func (out *agentsArchiveWorkerOutput) Write(p []byte) (int, error) {
	if len(p) > 8192-out.Len() {
		return 0, errors.New("Agents archive worker reply exceeded its bound")
	}
	return out.Buffer.Write(p)
}
