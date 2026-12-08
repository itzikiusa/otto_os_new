package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unicode/utf8"

	"otto/internal/spa"
)

type containerReadWorker struct {
	packages *spa.FirstPartyPluginUI
	tempDir  string
	slot     chan struct{}
}

type containerReadInput struct {
	Operation  string  `json:"operation"`
	Socket     string  `json:"socket"`
	All        *bool   `json:"all,omitempty"`
	ID         string  `json:"id,omitempty"`
	Tail       *uint32 `json:"tail,omitempty"`
	Since      *int64  `json:"since,omitempty"`
	Timestamps bool    `json:"timestamps,omitempty"`
}

// read declines absent, stale, overloaded and older workers. The ordinary
// host fallback may safely retry this bounded GET against the same endpoint.
func (w *containerReadWorker) read(ctx context.Context, input containerReadInput) json.RawMessage {
	select {
	case w.slot <- struct{}{}:
		defer func() { <-w.slot }()
	default:
		return nil
	}
	selected, ok := w.packages.ResolveActive("containers")
	if !ok || ctx.Err() != nil || !utf8.ValidString(input.Socket) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	scratch, err := os.MkdirTemp(w.tempDir, "container-read-")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(scratch)
	program := filepath.Join(scratch, "worker")
	if err := copyVerifiedSavedPlanner(selected.Worker, program); err != nil {
		return nil
	}

	request, _ := json.Marshal(struct {
		Version int                `json:"version"`
		Input   containerReadInput `json:"input"`
	}{1, input})

	cmd := exec.CommandContext(ctx, program)
	cmd.Dir = scratch
	cmd.Env = []string{"HOME=" + scratch, "TMPDIR=" + scratch, "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(append(request, '\n'))
	cmd.WaitDelay = 250 * time.Millisecond
	var reply containerReadFrame
	cmd.Stdout = &reply
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return nil
	}
	raw := reply.Bytes()
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || bytes.IndexByte(raw[:len(raw)-1], '\n') >= 0 || !utf8.Valid(raw) {
		return nil
	}
	fields, ok := uniqueSavedPlanObject(raw[:len(raw)-1])
	var version int
	if !ok || json.Unmarshal(fields["version"], &version) != nil || version != 1 || len(fields["error"]) != 0 {
		return nil
	}
	output := fields["output"]
	if len(output) == 0 {
		return nil
	}
	current, ok := w.packages.ResolveActive("containers")
	if !ok || current.Worker != selected.Worker {
		return nil
	}
	return output
}

type containerReadFrame struct {
	bytes.Buffer
}

func (w *containerReadFrame) Write(p []byte) (int, error) {
	if len(p) > containerReadLimit-w.Len() {
		return 0, errors.New("Containers worker reply exceeds frame limit")
	}
	return w.Buffer.Write(p)
}
