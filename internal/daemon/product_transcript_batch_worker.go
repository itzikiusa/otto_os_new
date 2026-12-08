package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"otto/internal/productrepo"
	"otto/internal/spa"
)

const productTranscriptBatchFrameBytes = 16 << 20
const productTranscriptBatchOperation = "transcript_search_batch"

func installedProductTranscriptBatchCounter(life context.Context, packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), temporary string, beginAttempt productTranscriptAttempt) productrepo.TranscriptBatchCounter {
	enabled, configured := lookup("OTTO_PRODUCT_GO_TRANSCRIPT_BATCH_SEARCH")
	if !configured || enabled != "1" || packages == nil || !filepath.IsAbs(temporary) {
		return nil
	}
	if beginAttempt == nil {
		beginAttempt = beginProductTranscriptWorkerAttempt
	}
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, rows []string, needle string, budget uint64) ([]uint64, bool) {
		if ctx.Err() != nil || life.Err() != nil {
			return nil, false
		}
		select {
		case permit <- struct{}{}:
		default:
			return nil, false
		}
		attempt, cancel := beginAttempt(ctx)
		stop := context.AfterFunc(life, cancel)
		defer stop()
		defer cancel()
		results := make(chan []uint64, 1)
		go func() {
			counts := runProductTranscriptBatchWorker(attempt, packages, temporary, rows, needle, budget)
			<-permit
			results <- counts
		}()
		select {
		case <-attempt.Done():
			return nil, false
		case counts := <-results:
			return counts, counts != nil && attempt.Err() == nil
		}
	}
}

type productTranscriptBatchPipe struct {
	input  io.Writer
	output *bufio.Reader
}

func (p productTranscriptBatchPipe) exchange(line []byte, output any) bool {
	if n, err := p.input.Write(line); err != nil || n != len(line) {
		return false
	}
	wire, err := p.output.ReadSlice('\n')
	if err != nil || bytes.ContainsRune(wire, '\r') {
		return false
	}
	var reply struct {
		Version int             `json:"version"`
		Output  json.RawMessage `json:"output"`
		Error   string          `json:"error"`
	}
	return json.Unmarshal(wire, &reply) == nil && reply.Version == 1 && reply.Error == "" &&
		len(reply.Output) > 0 && json.Unmarshal(reply.Output, output) == nil
}

func (p productTranscriptBatchPipe) supportsBatch() bool {
	const request = "{\"version\":1,\"input\":{\"operation\":\"transcript_search_capabilities\"}}\n"
	var capabilities struct {
		Operation     string `json:"operation"`
		MaxRows       int    `json:"max_rows"`
		MaxRowBytes   int    `json:"max_row_bytes"`
		MaxTextBytes  int    `json:"max_text_bytes"`
		MaxFrameBytes int    `json:"max_frame_bytes"`
	}
	return p.exchange([]byte(request), &capabilities) && capabilities.Operation == productTranscriptBatchOperation &&
		capabilities.MaxRows >= productrepo.MaxTranscriptBatchRows && capabilities.MaxRowBytes >= productrepo.MaxTranscriptBatchRowBytes &&
		capabilities.MaxTextBytes >= productrepo.MaxTranscriptBatchBytes && capabilities.MaxFrameBytes >= productTranscriptBatchFrameBytes
}

func encodeProductTranscriptBatch(rows []string, needle string, budget uint64) []byte {
	// Budget exact encoded row sizes before building the combined JSON frame.
	// The allowance covers the envelope, separators and the encoded needle.
	remaining := productTranscriptBatchFrameBytes - (6*len(needle) + 512)
	encoded := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		wire, err := json.Marshal(row)
		if err != nil || len(wire)+1 > remaining {
			return nil
		}
		remaining -= len(wire) + 1
		encoded = append(encoded, wire)
	}
	input := struct {
		Operation string            `json:"operation"`
		Rows      []json.RawMessage `json:"rows"`
		Needle    string            `json:"needle"`
		Folded    bool              `json:"folded"`
		Budget    uint64            `json:"budget"`
	}{Operation: productTranscriptBatchOperation, Rows: encoded, Needle: needle, Folded: true, Budget: budget}
	body, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{Version: 1, Input: input})
	if err != nil || len(body) >= productTranscriptBatchFrameBytes {
		return nil
	}
	return append(body, '\n')
}

func runProductTranscriptBatchWorker(ctx context.Context, packages *spa.FirstPartyPluginUI, temporary string, rows []string, needle string, budget uint64) []uint64 {
	if ctx.Err() != nil {
		return nil
	}
	dir, err := os.MkdirTemp(temporary, "otto-product-batch-search-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(dir)
	program := filepath.Join(dir, "worker")
	if !packages.MaterializeProductWorker(program) || ctx.Err() != nil {
		return nil
	}
	childContext, abort := context.WithCancel(ctx)
	defer abort()
	cmd := exec.CommandContext(childContext, program)
	cmd.Dir, cmd.Env = dir, []string{}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = productTranscriptWorkerBudget
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return nil
	}
	waited := false
	defer func() {
		if !waited {
			abort()
			_ = cmd.Wait()
		}
	}()
	pipe := productTranscriptBatchPipe{input: stdin, output: bufio.NewReaderSize(stdout, 2048)}
	if !pipe.supportsBatch() {
		return nil
	}
	request := encodeProductTranscriptBatch(rows, needle, budget)
	var result struct {
		Counts []uint64 `json:"counts"`
	}
	if request == nil || !pipe.exchange(request, &result) || stdin.Close() != nil {
		return nil
	}
	if _, err := pipe.output.ReadByte(); err != io.EOF {
		return nil
	}
	err = cmd.Wait()
	waited = true
	if err != nil || ctx.Err() != nil {
		return nil
	}
	return result.Counts
}
