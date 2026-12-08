package personalagents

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
	"strings"
	"time"
)

const maxDeliveryWorkerReplyBytes = 1 << 20

type personalAgentsDeliveryManifestV1 struct {
	Schema         int    `json:"schema"`
	Plugin         string `json:"plugin"`
	HostABI        int    `json:"host_abi"`
	WorkerProtocol int    `json:"worker_protocol"`
	Executable     struct {
		File   string `json:"file"`
		SHA256 string `json:"sha256"`
	} `json:"executable"`
}

type limitedDeliveryBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedDeliveryBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, errors.New("delivery worker reply exceeded size bound")
	}
	return b.buf.Write(p)
}

func readContainedRegularDeliveryFile(rootDir, name string) ([]byte, string, error) {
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
		return nil, "", errors.New("personal-agents plugin file must be a contained regular file")
	}
	canonTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, "", err
	}
	rel, err := filepath.Rel(canonRoot, canonTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, "", errors.New("personal-agents plugin file escapes canonical version directory")
	}
	raw, err := os.ReadFile(canonTarget)
	if err != nil {
		return nil, "", err
	}
	return raw, canonTarget, nil
}

func runValidatedPersonalAgentsWorkerFrame(ctx context.Context, versionDir string, timeout time.Duration, frame []byte) ([]byte, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	rawManifest, _, err := readContainedRegularDeliveryFile(versionDir, "otto-plugin.json")
	if err != nil {
		return nil, err
	}
	var m personalAgentsDeliveryManifestV1
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return nil, err
	}
	if m.Schema != 1 || m.Plugin != "personal-agents" || m.HostABI != 1 || m.WorkerProtocol != deliveryWorkerProtocolVersion || m.Executable.File == "" || m.Executable.SHA256 == "" || filepath.Base(m.Executable.File) != m.Executable.File {
		return nil, errors.New("personal-agents plugin manifest negotiation failed")
	}
	rawBin, binPath, err := readContainedRegularDeliveryFile(versionDir, m.Executable.File)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawBin)
	if hex.EncodeToString(sum[:]) != m.Executable.SHA256 {
		return nil, errors.New("personal-agents plugin worker sha256 mismatch")
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, binPath)
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(frame)
	out := &limitedDeliveryBuffer{limit: maxDeliveryWorkerReplyBytes}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	rawOut := out.buf.Bytes()
	if idx := bytes.IndexByte(rawOut, '\n'); idx >= 0 {
		rawOut = rawOut[:idx]
	}
	return bytes.TrimSpace(rawOut), nil
}

// NewValidatedPackageDeliveryPlanner verifies otto-plugin.json (schema=1,
// plugin="personal-agents", host_abi=1, worker_protocol=1), canonical
// non-symlink containment, and executable SHA-256 before running one bounded
// stdin/stdout worker_protocol=1 delivery plan with an empty child environment.
func NewValidatedPackageDeliveryPlanner(versionDir string, timeout time.Duration) DeliveryPlannerFunc {
	return NewProtocolDeliveryPlanner(func(ctx context.Context, frame []byte) ([]byte, error) {
		return runValidatedPersonalAgentsWorkerFrame(ctx, versionDir, timeout, frame)
	})
}

// NewToggledDeliveryPlanner gates optional Personal Agents delivery-plan worker
// execution strictly behind an explicit opt-in toggle (`enabled` or
// OTTO_ENABLE_PERSONAL_AGENTS_DELIVERY=1). When disabled or when versionDir is
// missing, returns nil so Engine executes native delivery hashing directly.
func NewToggledDeliveryPlanner(enabled bool, versionDir string, timeout time.Duration) DeliveryPlannerFunc {
	if !enabled {
		return nil
	}
	dir := strings.TrimSpace(versionDir)
	if dir == "" {
		return nil
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	return NewValidatedPackageDeliveryPlanner(dir, timeout)
}
