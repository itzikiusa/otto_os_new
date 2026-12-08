package gitservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"
)

const (
	defaultPlanWorkerTimeout = 2 * time.Second
	maxPlanWorkerStdoutBytes = 64 * 1024
)

type planWorkerRequest struct {
	Op    string       `json:"op"`
	Input GitPlanInput `json:"input"`
}

type planWorkerResponse struct {
	Handled bool              `json:"handled"`
	Plan    GitPlanNormalized `json:"plan"`
}

// ProtocolGitPlanNormalizer invokes an external installed Git worker binary
// over JSON stdio for pure plan normalization. It passes a minimal scrubbed
// environment (zero credentials, tokens, or repo paths) and cleanly declines
// on any non-zero exit, timeout, or handled=false reply.
type ProtocolGitPlanNormalizer struct {
	Command []string
	Timeout time.Duration
	Env     []string
}

func (p *ProtocolGitPlanNormalizer) NormalizePlan(ctx context.Context, in GitPlanInput) (GitPlanNormalized, bool, error) {
	if p == nil || len(p.Command) == 0 || strings.TrimSpace(p.Command[0]) == "" {
		return GitPlanNormalized{}, false, nil
	}
	budget := p.Timeout
	if budget <= 0 {
		budget = defaultPlanWorkerTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	payload, err := json.Marshal(planWorkerRequest{
		Op:    "git.plan.normalize",
		Input: in,
	})
	if err != nil {
		return GitPlanNormalized{}, false, err
	}

	cmd := exec.CommandContext(runCtx, p.Command[0], p.Command[1:]...)
	// Scrubbed environment: never inherit daemon tokens, secrets, or profile env.
	env := []string{"LC_ALL=C"}
	env = append(env, p.Env...)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(payload)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &limitedBuffer{buf: &stdout, limit: maxPlanWorkerStdoutBytes}
	cmd.Stderr = &limitedBuffer{buf: &stderr, limit: 8192}

	if err := cmd.Run(); err != nil {
		return GitPlanNormalized{}, false, err
	}
	var resp planWorkerResponse
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &resp); err != nil {
		return GitPlanNormalized{}, false, err
	}
	if !resp.Handled {
		return GitPlanNormalized{}, false, nil
	}
	if resp.Plan.NormalizedBy == "" {
		resp.Plan.NormalizedBy = "worker"
	}
	return resp.Plan, true, nil
}

type limitedBuffer struct {
	buf   *bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		return 0, io.ErrShortWrite
	}
	if len(p) > rem {
		_, _ = l.buf.Write(p[:rem])
		return 0, errors.New("plan worker response exceeded limit")
	}
	return l.buf.Write(p)
}
