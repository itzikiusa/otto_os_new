package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"otto/internal/spa"
	"otto/internal/telemetry"
)

const savedCodexPlanner = "plugin.threads.codex_resume"
const savedCodexPlanLimit = 32 * 1024

// SavedThreadPackageOptions is trusted boot configuration. Preparation must
// return launch facts for an owned structured app-server with a private
// environment and provider confinement. Preparation never starts a process. This path never searches for or selects a terminal.
type SavedThreadPackageOptions struct {
	TempDir      string
	PrepareCodex func(context.Context, SavedThreadResume) (PreparedSavedCodex, error)
}

// SavedThreadFreshCodexOptions enables the installed, ordinary Codex Create
// adapter when the host can prepare both owned transports. An omitted request
// mode still requires the trusted preparer to approve the configured default.
type SavedThreadFreshCodexOptions struct {
	SavedThreadPackageOptions
	PrepareFreshCodex func(context.Context, SavedThreadCreateSpec) (PreparedSavedCodex, error)
}

type PreparedSavedCodex struct {
	Program, CWD, Version string
	Args, Environment     []string
}

type codexPlanFacts struct {
	CWD      string  `json:"cwd"`
	ThreadID string  `json:"thread_id"`
	Model    *string `json:"model"`
	Approval string  `json:"approval_policy"`
	Sandbox  string  `json:"sandbox"`
}

func savedCodexFacts(s SavedThreadResume) (codexPlanFacts, error) {
	if s.Provider != "codex" || s.AccessMode != "approval-required" || !filepath.IsAbs(s.CWD) ||
		s.NativeThreadID == "" || len(s.CWD)+len(s.NativeThreadID)+len(s.Model) > 4096 {
		return codexPlanFacts{}, continuationConflict("this provider or saved mode needs its existing structured runtime")
	}
	facts := codexPlanFacts{CWD: s.CWD, ThreadID: s.NativeThreadID, Approval: "untrusted", Sandbox: "read-only"}
	if s.Model != "" {
		facts.Model = &s.Model
	}
	return facts, nil
}

func measureSavedCodexPlan(ctx context.Context, facts codexPlanFacts, call func(context.Context, []byte) ([]byte, error)) (json.RawMessage, error) {
	return telemetry.MeasureResult(ctx, savedCodexPlanner, func(ctx context.Context) (json.RawMessage, error) {
		// Trace headers, prompt, process environment and owner/workspace
		// IDs have no role in the package's pure serialization operation.
		wire, err := encodeSavedCodexPlan(facts)
		if err != nil {
			return nil, err
		}
		reply, err := call(ctx, wire)
		if err != nil {
			return nil, err
		}
		return acceptSavedCodexPlan(reply, facts)
	})
}

func encodeSavedCodexPlan(facts codexPlanFacts) ([]byte, error) {
	wire, err := json.Marshal(struct {
		Version int                       `json:"version"`
		Input   map[string]codexPlanFacts `json:"input"`
	}{1, map[string]codexPlanFacts{"codex_resume": facts}})
	if err != nil {
		return nil, continuationStoreError()
	}
	return append(wire, '\n'), nil
}

func acceptSavedCodexPlan(frame []byte, facts codexPlanFacts) (json.RawMessage, error) {
	if len(frame) > savedCodexPlanLimit || !bytes.HasSuffix(frame, []byte("\n")) {
		return nil, continuationConflict("invalid Threads worker frame")
	}
	frame = frame[:len(frame)-1]
	if bytes.ContainsAny(frame, "\r\n") {
		return nil, continuationConflict("multiple Threads worker frames")
	}
	reply, ok := uniqueSavedPlanObject(frame)
	if !ok || len(reply) != 2 || string(reply["version"]) != "1" {
		return nil, continuationConflict("invalid Threads worker envelope")
	}
	if string(reply["error"]) == `"invalid worker request"` {
		return nil, continuationConflict("selected Threads worker does not support Codex resume planning")
	}
	output := reply["output"]
	params, ok := uniqueSavedPlanObject(output)
	if !ok {
		return nil, continuationConflict("Threads worker did not return a resume plan")
	}
	fields := map[string]any{"cwd": facts.CWD, "threadId": facts.ThreadID,
		"approvalPolicy": facts.Approval, "sandbox": facts.Sandbox, "excludeTurns": true}
	if facts.Model != nil {
		fields["model"] = *facts.Model
	}
	if len(params) != len(fields) {
		return nil, continuationConflict("Threads worker changed resume fields")
	}
	for name, want := range fields {
		var got any
		if err := json.Unmarshal(params[name], &got); err != nil || got != want {
			return nil, continuationConflict("Threads worker changed saved resume routing")
		}
	}
	return output, nil
}

func uniqueSavedPlanObject(raw []byte) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		fields[key] = value
	}
	close, err := decoder.Token()
	if err != nil || close != json.Delim('}') {
		return nil, false
	}
	_, err = decoder.Token()
	return fields, errors.Is(err, io.EOF)
}

type boundedPlannerOutput struct{ bytes.Buffer }

func (b *boundedPlannerOutput) Write(p []byte) (int, error) {
	if len(p) > savedCodexPlanLimit-b.Len() {
		return 0, errors.New("Threads worker reply exceeds bound")
	}
	return b.Buffer.Write(p)
}

func callSelectedSavedPlanner(ctx context.Context, tempDir string, worker spa.VerifiedFirstPartyWorker, frame []byte) ([]byte, error) {
	dir, err := os.MkdirTemp(tempDir, "otth-")
	if err != nil {
		return nil, continuationStoreError()
	}
	defer os.RemoveAll(dir)
	program := filepath.Join(dir, "worker")
	if err := copyVerifiedSavedPlanner(worker, program); err != nil {
		return nil, continuationConflict("Threads worker changed before execution")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "LANG=C", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(frame)
	var reply boundedPlannerOutput
	cmd.Stdout, cmd.Stderr = &reply, io.Discard
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return nil, continuationConflict("selected Threads worker could not plan resume")
	}
	return reply.Bytes(), nil
}

func copyVerifiedSavedPlanner(worker spa.VerifiedFirstPartyWorker, output string) error {
	// Execute the private verified bytes, never a path that an activation
	// replacement can swap between attestation and exec.
	const maxWorker = 64 * 1024 * 1024
	source, err := os.Open(worker.Path)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > maxWorker {
		return errors.New("invalid verified worker file")
	}
	dest, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o500)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(dest, sum), io.LimitReader(source, maxWorker+1))
	if err := errors.Join(copyErr, dest.Close()); err != nil {
		return err
	}
	if n != info.Size() || hex.EncodeToString(sum.Sum(nil)) != worker.SHA256 {
		return errors.New("verified worker digest changed")
	}
	return nil
}
