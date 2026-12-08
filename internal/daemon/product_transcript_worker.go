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

	"otto/internal/productrepo"
	"otto/internal/spa"
)

const productTranscriptWorkerBudget = 250 * time.Millisecond

type productTranscriptAttempt func(context.Context) (context.Context, context.CancelFunc)

func beginProductTranscriptWorkerAttempt(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, productTranscriptWorkerBudget)
}

type productTranscriptInput struct {
	Text   string `json:"text"`
	Needle string `json:"needle"`
	Folded bool   `json:"folded"`
	Budget uint64 `json:"budget"`
}

type productTranscriptResult struct {
	count uint64
	ok    bool
}

func installedProductTranscriptCounter(life context.Context, packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), temporary string, beginAttempt productTranscriptAttempt) productrepo.TranscriptCounter {
	enabled, _ := lookup("OTTO_PRODUCT_GO_TRANSCRIPT_SEARCH")
	if enabled != "1" || packages == nil || !filepath.IsAbs(temporary) {
		return nil
	}
	if beginAttempt == nil {
		beginAttempt = beginProductTranscriptWorkerAttempt
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, text, needle string, budget uint64) (uint64, bool) {
		if ctx.Err() != nil || life.Err() != nil {
			return 0, false
		}
		select {
		case permit <- struct{}{}:
		default:
			return 0, false
		}
		attempt, cancel := beginAttempt(ctx)
		stop := context.AfterFunc(life, cancel)
		defer stop()
		defer cancel()
		reply := make(chan productTranscriptResult, 1)
		go func() {
			// A caller timing out must not admit another executable while
			// this call is still verifying or reaping the previous one.
			defer func() { <-permit }()
			reply <- runProductTranscriptWorker(attempt, packages, temporary,
				productTranscriptInput{Text: text, Needle: needle, Folded: true, Budget: budget})
		}()
		select {
		case <-attempt.Done():
			return 0, false
		case result := <-reply:
			return result.count, result.ok && attempt.Err() == nil
		}
	}
}

func runProductTranscriptWorker(ctx context.Context, packages *spa.FirstPartyPluginUI, temporary string, input productTranscriptInput) productTranscriptResult {
	var fallback productTranscriptResult
	if ctx.Err() != nil {
		return fallback
	}
	frame, err := json.Marshal(struct {
		Version int                    `json:"version"`
		Input   productTranscriptInput `json:"input"`
	}{Version: 1, Input: input})
	if err != nil {
		return fallback
	}
	dir, err := os.MkdirTemp(temporary, "otto-product-search-")
	if err != nil {
		return fallback
	}
	defer os.RemoveAll(dir)
	program := filepath.Join(dir, "worker")
	if !packages.MaterializeProductWorker(program) || ctx.Err() != nil {
		return fallback
	}
	cmd := exec.CommandContext(ctx, program)
	cmd.Dir = dir
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	var output productTranscriptReply
	cmd.Stdout, cmd.Stderr = &output, io.Discard
	cmd.WaitDelay = productTranscriptWorkerBudget
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return fallback
	}
	wire := output.Bytes()
	if !bytes.HasSuffix(wire, []byte("\n")) || bytes.ContainsAny(wire[:len(wire)-1], "\r\n") {
		return fallback
	}
	var result struct {
		Version int     `json:"version"`
		Output  *uint64 `json:"output"`
		Error   string  `json:"error"`
	}
	if err := json.Unmarshal(wire, &result); err != nil || result.Version != 1 ||
		result.Output == nil || result.Error != "" || *result.Output > input.Budget {
		return fallback
	}
	return productTranscriptResult{count: *result.Output, ok: true}
}

type productTranscriptReply struct{ bytes.Buffer }

func (r *productTranscriptReply) Write(p []byte) (int, error) {
	if len(p) > 512-r.Len() {
		return 0, errors.New("Product worker reply exceeded its bound")
	}
	return r.Buffer.Write(p)
}
