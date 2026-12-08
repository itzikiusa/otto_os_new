package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"otto/internal/spa"
	"otto/internal/vault"
)

const (
	envVaultNoteReadWorker  = "OTTO_ENABLE_INSTALLED_VAULT_NOTE_READ"
	vaultProjectionTimeout  = time.Second
	maxVaultProjectionReply = 16 * 1024 * 1024
)

func installedVaultNoteProjector(dataDir string, env []string) vault.NoteBodyProjector {
	lookup := lookupEnvFrom(env)
	on, _ := lookup(envVaultNoteReadWorker)
	if strings.TrimSpace(on) != "1" || (runtime.GOOS != "darwin" && runtime.GOOS != "linux") {
		return nil
	}
	root := spa.ResolveFirstPartyPluginDir(lookup, dataDir)
	return func(ctx context.Context, body string) (vault.NoteBodyProjection, error) {
		worker, err := verifiedInstalledVaultWorker(root)
		if err != nil {
			return vault.NoteBodyProjection{}, err
		}
		return runVaultNoteProjection(ctx, dataDir, worker, body)
	}
}

// Both installed Vault modes must bind the executable to a worker-kind
// selection. A UI-only package never authorizes an executable.
func verifiedInstalledVaultWorker(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", errors.New("installed Vault worker directory is not absolute")
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	active, err := readCanonicalBoundedRegular(filepath.Join(canonicalRoot, "vault", "active.json"), firstPartyMaxActivationBytes)
	if err != nil {
		return "", err
	}
	version, ok := verifyWorkerActivePackage(canonicalRoot, "vault", active)
	if !ok {
		return "", errors.New("installed Vault worker absent")
	}
	worker := fmt.Sprintf("otto-plugin-vault-%s-%s", runtime.GOOS, runtime.GOARCH)
	return filepath.Join(canonicalRoot, "vault", "versions", version, worker), nil
}

func runVaultNoteProjection(ctx context.Context, dataDir, worker, body string) (vault.NoteBodyProjection, error) {
	if err := ctx.Err(); err != nil {
		return vault.NoteBodyProjection{}, err
	}
	// The worker's --note-body-fd protocol sees neither the original note
	// descriptor nor a pathname. Unlink our snapshot before starting it and
	// close the writable copy of the descriptor before making the call.
	snapshot, err := os.CreateTemp(dataDir, ".vault-note-projection-*")
	if err != nil {
		return vault.NoteBodyProjection{}, err
	}
	defer snapshot.Close()
	name := snapshot.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()
	if _, err := io.WriteString(snapshot, body); err != nil {
		return vault.NoteBodyProjection{}, err
	}
	readonly, err := os.Open(name)
	if err != nil {
		return vault.NoteBodyProjection{}, err
	}
	defer readonly.Close()
	original, err := snapshot.Stat()
	if err != nil {
		return vault.NoteBodyProjection{}, err
	}
	captured, err := readonly.Stat()
	if err != nil || !os.SameFile(original, captured) || captured.Size() != int64(len(body)) {
		return vault.NoteBodyProjection{}, errors.New("Vault worker snapshot changed")
	}
	if err := os.Remove(name); err != nil {
		return vault.NoteBodyProjection{}, err
	}
	name = ""
	if err := snapshot.Close(); err != nil {
		return vault.NoteBodyProjection{}, err
	}

	callCtx, cancel := context.WithTimeout(ctx, vaultProjectionTimeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, worker, "--note-body-fd", "0")
	cmd.Env = []string{}
	cmd.Dir = filepath.Dir(worker)
	cmd.Stdin = readonly
	cmd.WaitDelay = 100 * time.Millisecond
	var output vaultProjectionBuffer
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return vault.NoteBodyProjection{}, err
	}
	var reply struct {
		Version int                       `json:"version"`
		Output  *vault.NoteBodyProjection `json:"output"`
	}
	if err := json.Unmarshal(output.buf.Bytes(), &reply); err != nil || reply.Version != 1 || reply.Output == nil {
		return vault.NoteBodyProjection{}, errors.New("invalid Vault worker note projection")
	}
	return *reply.Output, nil
}

type vaultProjectionBuffer struct{ buf bytes.Buffer }

func (out *vaultProjectionBuffer) Write(p []byte) (int, error) {
	if len(p) >= maxVaultProjectionReply-out.buf.Len() {
		return 0, errors.New("Vault worker projection exceeded reply limit")
	}
	return out.buf.Write(p)
}
