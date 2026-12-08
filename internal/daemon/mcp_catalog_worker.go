package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"otto/internal/spa"
)

const (
	// This rollout admits the existing signed protocol-v1 worker. A different
	// installed worker retains native discovery until it is qualified.
	mcpCatalogWorkerSHA = "3825f7111229b6b04b8412f38dab0e8dd0fedae723337183a65b24f6f7d06b70"
	mcpCatalogBudget    = 40 * time.Millisecond
	mcpCatalogFrameSize = 512 * 1024
)

// The native window and daemon serve assets in separate processes. An
// admitted Library list can warm the daemon verifier without waiting for it.
// Keep one verification in flight and throttle repeat reads of invalid state.
func prepareMCPProviderCatalog(ctx context.Context, verify func()) func() {
	var mu sync.Mutex
	var nextRead time.Time
	return func() {
		if ctx.Err() != nil || !mu.TryLock() {
			return
		}
		now := time.Now()
		if now.Before(nextRead) {
			mu.Unlock()
			return
		}
		nextRead = now.Add(time.Second)
		go func() {
			defer mu.Unlock()
			if ctx.Err() == nil {
				verify()
			}
		}()
	}
}

func installedMCPProviderCatalog(packages *spa.FirstPartyPluginUI) func(context.Context, []byte) ([]byte, bool) {
	if packages == nil {
		return nil
	}
	return boundedMCPProviderCatalog(func() (spa.CachedMCPWorker, bool) {
		return packages.TryCachedMCPWorker(mcpCatalogWorkerSHA)
	}, runMCPProviderCatalog)
}

func boundedMCPProviderCatalog(
	selectWorker func() (spa.CachedMCPWorker, bool),
	run func(context.Context, spa.CachedMCPWorker, []byte) []byte,
) func(context.Context, []byte) ([]byte, bool) {
	permit := make(chan struct{}, 1)
	return func(ctx context.Context, input []byte) ([]byte, bool) {
		if ctx.Err() != nil || len(input) == 0 || len(input) > mcpCatalogFrameSize-64 {
			return nil, false
		}
		select {
		case permit <- struct{}{}:
		default:
			return nil, false
		}
		worker, ok := selectWorker()
		if !ok {
			<-permit
			return nil, false
		}
		attempt, cancel := context.WithTimeout(ctx, mcpCatalogBudget)
		defer cancel()
		reply := make(chan []byte, 1)
		go func() {
			// Filesystem observation and command start can block beyond the
			// caller's deadline. Keep this permit until this actual attempt ends.
			defer func() { <-permit }()
			reply <- run(attempt, worker, input)
		}()
		select {
		case output := <-reply:
			return output, output != nil && attempt.Err() == nil
		case <-attempt.Done():
			return nil, false
		}
	}
}

func runMCPProviderCatalog(ctx context.Context, worker spa.CachedMCPWorker, input []byte) []byte {
	frame := append([]byte(`{"version":1,"input":`), input...)
	frame = append(frame, '}', '\n')
	cmd := exec.CommandContext(ctx, worker.Executable())
	cmd.Env = []string{}
	cmd.Dir = filepath.Dir(worker.Executable())
	cmd.Stdin = bytes.NewReader(frame)
	out := &mcpCatalogReply{}
	cmd.Stdout = out
	cmd.WaitDelay = mcpCatalogBudget
	// CommandContext also checks cancellation at Start. The final stamp check
	// narrows the existing path-to-exec window without holding a verifier lock.
	if ctx.Err() != nil || !worker.RecheckForLaunch() || ctx.Err() != nil {
		return nil
	}
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return nil
	}
	var response struct {
		Version int             `json:"version"`
		Output  json.RawMessage `json:"output"`
		Error   string          `json:"error"`
	}
	if err := json.Unmarshal(out.buffer.Bytes(), &response); err != nil || response.Version != 1 || response.Error != "" {
		return nil
	}
	return response.Output
}

type mcpCatalogReply struct{ buffer bytes.Buffer }

func (w *mcpCatalogReply) Write(p []byte) (int, error) {
	if len(p) > mcpCatalogFrameSize-w.buffer.Len() {
		return 0, errors.New("MCP catalog worker reply exceeded its bound")
	}
	return w.buffer.Write(p)
}
