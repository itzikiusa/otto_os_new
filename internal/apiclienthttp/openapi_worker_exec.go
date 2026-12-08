package apiclienthttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/apiclient"
)

type pluginManifestV1 struct {
	Schema         int    `json:"schema"`
	Plugin         string `json:"plugin"`
	HostABI        int    `json:"host_abi"`
	WorkerProtocol int    `json:"worker_protocol"`
	Executable     struct {
		File   string `json:"file"`
		SHA256 string `json:"sha256"`
	} `json:"executable"`
}

func readContainedRegularFile(rootDir, name string) ([]byte, string, error) {
	canonRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return nil, "", err
	}
	target := filepath.Join(canonRoot, name)
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, "", errors.New("api plugin file must be a contained regular file")
	}
	canonTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(canonRoot, canonTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, "", errors.New("api plugin file escapes canonical version directory")
	}
	raw, err := os.ReadFile(canonTarget)
	if err != nil {
		return nil, "", err
	}
	return raw, canonTarget, nil
}

// NewValidatedPackageOpenAPIExporter verifies otto-plugin.json (schema=1, plugin="api",
// worker_protocol=1), canonical non-symlink containment, and executable SHA-256 before
// running one bounded stdin/stdout protocolVersion=1 export. Any validation or runtime
// failure declines cleanly so http.go falls back to native apiclient.CollectionToOpenAPI.
func executeValidatedPackageFrame(ctx context.Context, versionDir string, timeout time.Duration, frame []byte) ([]byte, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	rawManifest, _, err := readContainedRegularFile(versionDir, "otto-plugin.json")
	if err != nil {
		return nil, err
	}
	var m pluginManifestV1
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return nil, err
	}
	if m.Schema != 1 || m.Plugin != "api" || m.WorkerProtocol != openAPIWorkerProtocolVersion || m.Executable.File == "" || m.Executable.SHA256 == "" || filepath.Base(m.Executable.File) != m.Executable.File {
		return nil, errors.New("api plugin manifest negotiation failed")
	}
	rawBin, binPath, err := readContainedRegularFile(versionDir, m.Executable.File)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawBin)
	if hex.EncodeToString(sum[:]) != m.Executable.SHA256 {
		return nil, errors.New("api plugin worker sha256 mismatch")
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binPath)
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(frame)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func NewValidatedPackageOpenAPIExporter(versionDir string, timeout time.Duration) func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error) {
	return NewProtocolOpenAPIExporter(func(ctx context.Context, frame []byte) ([]byte, error) {
		return executeValidatedPackageFrame(ctx, versionDir, timeout, frame)
	})
}
