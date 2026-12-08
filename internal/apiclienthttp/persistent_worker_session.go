package apiclienthttp

import (
	"bufio"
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
	"sync"
	"time"

	"otto/internal/apiclient"
)

const (
	defaultPersistentWorkerTimeout = 2 * time.Second
	defaultPersistentWorkerIdleTTL = 30 * time.Second
	maxPersistentWorkerFrameBytes  = 16 * 1024 * 1024
)

var (
	errPersistentWorkerClosed    = errors.New("api persistent worker session closed")
	errPersistentWorkerOversized = errors.New("api persistent worker frame exceeds 16 MiB limit")
	errPersistentWorkerFrame     = errors.New("api persistent worker frame must be non-empty single-line NDJSON")
)

type fileFingerprint struct {
	canonPath string
	stamp     fileIdentityStamp
}

// PersistentWorkerAttestation represents one freshly byte-verified executable
// attestation produced by the host package verifier (e.g. spa.FirstPartyPluginUI).
// Recheck must return true ONLY while canonical package path, active selector,
// signed manifest, executable identity and size/change timestamps remain
// unchanged and the verifier entry has not been evicted or republished.
type PersistentWorkerAttestation struct {
	VersionDir string
	Executable string
	Recheck    func() bool
}

// PersistentWorkerSessionGate binds a PersistentPackageWorkerSession to the
// host's live edition check and shared package verifier without duplicating
// verifier cache state inside apiclienthttp.
type PersistentWorkerSessionGate struct {
	// EditionEnabled runs live on every call (never cached).
	EditionEnabled func() bool
	// VerifyFresh performs a full uncached byte-level verification of
	// active.json, manifest, and executable bytes before every new spawn.
	VerifyFresh func() (PersistentWorkerAttestation, bool)
}

type liveWorkerProcess struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   io.ReadCloser
	reader   *bufio.Reader
	manifest fileFingerprint
	binary   fileFingerprint
	waitDone chan struct{}
	waitErr  error

	closeStdinOnce  sync.Once
	closeStdoutOnce sync.Once
}

func (p *liveWorkerProcess) closeStdin() {
	if p == nil {
		return
	}
	p.closeStdinOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
	})
}

func (p *liveWorkerProcess) closeStdout() {
	if p == nil {
		return
	}
	p.closeStdoutOnce.Do(func() {
		if p.stdout != nil {
			_ = p.stdout.Close()
		}
	})
}

func (p *liveWorkerProcess) killProcess() {
	if p != nil && p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

func (p *liveWorkerProcess) pid() int {
	if p != nil && p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *liveWorkerProcess) alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.waitDone:
		return false
	default:
		return true
	}
}

func (p *liveWorkerProcess) stop(force bool) {
	if p == nil {
		return
	}
	p.closeStdin()
	if force {
		p.killProcess()
		p.closeStdout()
	}
	select {
	case <-p.waitDone:
	case <-time.After(250 * time.Millisecond):
		p.killProcess()
		p.closeStdout()
		<-p.waitDone
	}
	p.closeStdout()
}

// PersistentPackageWorkerSession manages at most one lazily-spawned,
// idle-reaped, empty-Env otto-plugin-api child process over newline-delimited
// protocol v1 stdin/stdout framing. It is strictly opt-in and leaves existing
// per-call executeValidatedPackageFrame defaults untouched.
type PersistentPackageWorkerSession struct {
	versionDir        string
	resolveVersionDir func() (string, bool)
	gate              *PersistentWorkerSessionGate
	timeout           time.Duration
	idleTTL           time.Duration

	sem      chan struct{}
	closedCh chan struct{}

	mu               sync.Mutex
	closed           bool
	activeVersionDir string
	attestation      PersistentWorkerAttestation
	proc             *liveWorkerProcess
	idleTimer        *time.Timer
	idleGen          uint64
	lastUsed         time.Time

	// Test seam: optional custom process factory; nil uses verified package spawn.
	spawnForTest func(manifestFP, binFP fileFingerprint) (*liveWorkerProcess, error)
}

func NewPersistentPackageWorkerSession(versionDir string, timeout, idleTTL time.Duration) *PersistentPackageWorkerSession {
	if timeout <= 0 {
		timeout = defaultPersistentWorkerTimeout
	}
	if idleTTL <= 0 {
		idleTTL = defaultPersistentWorkerIdleTTL
	}
	dir := strings.TrimSpace(versionDir)
	return &PersistentPackageWorkerSession{
		versionDir:       dir,
		activeVersionDir: dir,
		timeout:          timeout,
		idleTTL:          idleTTL,
		sem:              make(chan struct{}, 1),
		closedCh:         make(chan struct{}),
	}
}

// NewDynamicPersistentPackageWorkerSession resolves the active attested
// version directory (and edition eligibility) before every call. If the active
// package version changes or becomes unavailable/disabled, any live child
// process is torn down promptly before spawning or falling back to native.
func NewDynamicPersistentPackageWorkerSession(resolveVersionDir func() (string, bool), timeout, idleTTL time.Duration) *PersistentPackageWorkerSession {
	if resolveVersionDir == nil {
		return nil
	}
	s := NewPersistentPackageWorkerSession("", timeout, idleTTL)
	s.resolveVersionDir = resolveVersionDir
	return s
}

// NewAttestedPersistentPackageWorkerSession reuses a live verified child ONLY
// while live edition eligibility and the shared host verifier's attestation
// recheck prove canonical root, active selector, signed manifest, executable
// identity, and size/change timestamps unchanged. Every new spawn, retirement,
// or stale recheck runs gate.VerifyFresh (full byte-level verification) and
// never falls back to cached authority.
func NewAttestedPersistentPackageWorkerSession(gate PersistentWorkerSessionGate, timeout, idleTTL time.Duration) *PersistentPackageWorkerSession {
	if gate.VerifyFresh == nil {
		return nil
	}
	s := NewPersistentPackageWorkerSession("", timeout, idleTTL)
	g := gate
	s.gate = &g
	return s
}

// NewToggledPersistentPackageWorkerSession returns nil when disabled or when
// versionDir is missing, preserving current per-call or native defaults.
func NewToggledPersistentPackageWorkerSession(enabled bool, versionDir string, timeout, idleTTL time.Duration) *PersistentPackageWorkerSession {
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
	return NewPersistentPackageWorkerSession(dir, timeout, idleTTL)
}

// ActivePID returns the live worker child PID, or 0 if idle/stopped/closed.
func (s *PersistentPackageWorkerSession) ActivePID() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil || !s.proc.alive() {
		return 0
	}
	return s.proc.pid()
}

func (s *PersistentPackageWorkerSession) OpenAPIExporter() func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error) {
	if s == nil {
		return nil
	}
	return NewProtocolOpenAPIExporter(s.Exchange)
}

func (s *PersistentPackageWorkerSession) AutomationStepEvaluator() apiclient.StepEvaluator {
	if s == nil {
		return nil
	}
	return NewProtocolAutomationStepEvaluator(s.Exchange)
}

func (s *PersistentPackageWorkerSession) CurlImporter() func(context.Context, string) (apiclient.ParsedCurl, error) {
	if s == nil {
		return nil
	}
	return NewProtocolCurlImporter(s.Exchange)
}

func statContainedFingerprint(rootDir, name string) (fileFingerprint, error) {
	canonRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return fileFingerprint{}, err
	}
	target := filepath.Join(canonRoot, name)
	fi, err := os.Lstat(target)
	if err != nil {
		return fileFingerprint{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fileFingerprint{}, errors.New("api plugin file must be a contained regular file")
	}
	canonTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fileFingerprint{}, err
	}
	rel, err := filepath.Rel(canonRoot, canonTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fileFingerprint{}, errors.New("api plugin file escapes canonical version directory")
	}
	stamp, err := statFileIdentityStamp(fi)
	if err != nil {
		return fileFingerprint{}, err
	}
	return fileFingerprint{
		canonPath: canonTarget,
		stamp:     stamp,
	}, nil
}

func fingerprintUnchanged(fp fileFingerprint) bool {
	if fp.canonPath == "" {
		return false
	}
	resolved, err := filepath.EvalSymlinks(fp.canonPath)
	if err != nil || resolved != fp.canonPath {
		return false
	}
	fi, err := os.Lstat(fp.canonPath)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return false
	}
	cur, err := statFileIdentityStamp(fi)
	if err != nil {
		return false
	}
	return cur == fp.stamp
}

func (s *PersistentPackageWorkerSession) spawnAttested(att PersistentWorkerAttestation) (*liveWorkerProcess, error) {
	if att.Recheck == nil || !att.Recheck() {
		return nil, errors.New("api persistent worker attestation stale before spawn")
	}
	if s.spawnForTest != nil {
		return s.spawnForTest(fileFingerprint{canonPath: att.VersionDir}, fileFingerprint{canonPath: att.Executable})
	}
	if strings.TrimSpace(att.Executable) == "" {
		return nil, errors.New("api persistent worker attestation executable missing")
	}
	cmd := exec.Command(att.Executable)
	cmd.Env = []string{}
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if !att.Recheck() {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, errors.New("api persistent worker attestation changed before start")
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	proc := &liveWorkerProcess{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		reader:   bufio.NewReaderSize(stdout, 8192),
		waitDone: make(chan struct{}),
	}
	go func() {
		proc.waitErr = cmd.Wait()
		close(proc.waitDone)
	}()
	if !att.Recheck() {
		proc.stop(true)
		return nil, errors.New("api persistent worker attestation changed during start")
	}
	return proc, nil
}

func (s *PersistentPackageWorkerSession) verifyAndSpawn(versionDir string) (*liveWorkerProcess, error) {
	if s.spawnForTest != nil {
		return s.spawnForTest(fileFingerprint{canonPath: "test-manifest"}, fileFingerprint{canonPath: "test-bin"})
	}
	manifestFP, err := statContainedFingerprint(versionDir, "otto-plugin.json")
	if err != nil {
		return nil, err
	}
	rawManifest, _, err := readContainedRegularFile(versionDir, "otto-plugin.json")
	if err != nil {
		return nil, err
	}
	var m pluginManifestV1
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		return nil, err
	}
	if m.Schema != 1 || m.Plugin != "api" || m.WorkerProtocol != openAPIWorkerProtocolVersion ||
		m.Executable.File == "" || m.Executable.SHA256 == "" || filepath.Base(m.Executable.File) != m.Executable.File {
		return nil, errors.New("api plugin manifest negotiation failed")
	}
	binFP, err := statContainedFingerprint(versionDir, m.Executable.File)
	if err != nil {
		return nil, err
	}
	rawBin, binPath, err := readContainedRegularFile(versionDir, m.Executable.File)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(rawBin)
	if hex.EncodeToString(sum[:]) != m.Executable.SHA256 {
		return nil, errors.New("api plugin worker sha256 mismatch")
	}
	if !fingerprintUnchanged(manifestFP) || !fingerprintUnchanged(binFP) {
		return nil, errors.New("api plugin worker changed during verification")
	}
	cmd := exec.Command(binPath)
	cmd.Env = []string{}
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	proc := &liveWorkerProcess{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		reader:   bufio.NewReaderSize(stdout, 8192),
		manifest: manifestFP,
		binary:   binFP,
		waitDone: make(chan struct{}),
	}
	go func() {
		proc.waitErr = cmd.Wait()
		close(proc.waitDone)
	}()
	if !fingerprintUnchanged(manifestFP) || !fingerprintUnchanged(binFP) {
		proc.stop(true)
		return nil, errors.New("api plugin worker changed during start")
	}
	return proc, nil
}

func (s *PersistentPackageWorkerSession) stopTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	s.idleGen++
}

func (s *PersistentPackageWorkerSession) armIdleLocked() {
	if s.closed || s.proc == nil || s.idleTTL <= 0 {
		s.stopTimerLocked()
		return
	}
	s.lastUsed = time.Now()
	if s.idleTimer != nil {
		return
	}
	gen := s.idleGen
	s.idleTimer = time.AfterFunc(s.idleTTL, func() {
		// Only reap when no Exchange is holding the serialized slot.
		select {
		case s.sem <- struct{}{}:
			defer func() { <-s.sem }()
		default:
			s.mu.Lock()
			if !s.closed && s.idleGen == gen && s.proc != nil && s.idleTimer != nil {
				s.idleTimer.Reset(s.idleTTL)
			}
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		if s.closed || s.idleGen != gen || s.proc == nil {
			s.idleTimer = nil
			s.mu.Unlock()
			return
		}
		if remaining := s.idleTTL - time.Since(s.lastUsed); remaining > 0 {
			if s.idleTimer != nil {
				s.idleTimer.Reset(remaining)
			}
			s.mu.Unlock()
			return
		}
		proc := s.proc
		s.proc = nil
		s.attestation = PersistentWorkerAttestation{}
		s.activeVersionDir = ""
		s.idleTimer = nil
		s.mu.Unlock()
		proc.stop(false)
	})
}

func (s *PersistentPackageWorkerSession) detachProc(expected *liveWorkerProcess) *liveWorkerProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc != nil && (expected == nil || s.proc == expected) {
		p := s.proc
		s.proc = nil
		s.attestation = PersistentWorkerAttestation{}
		s.activeVersionDir = ""
		s.stopTimerLocked()
		return p
	}
	return nil
}

// Exchange sends one single-line NDJSON frame over the verified persistent
// worker pipe and returns the bounded single-line JSON reply. Queued callers
// cancel promptly on ctx.Done() or session Close() without disturbing the
// active call. Any timeout, cancellation, EOF, framing error, or oversized
// reply tears down the child immediately so a desynced pipe is never reused.
func (s *PersistentPackageWorkerSession) Exchange(ctx context.Context, frame []byte) ([]byte, error) {
	if s == nil {
		return nil, errPersistentWorkerClosed
	}
	if len(frame) == 0 || len(frame) > maxPersistentWorkerFrameBytes {
		return nil, errPersistentWorkerOversized
	}
	trimmed := bytes.TrimSuffix(frame, []byte{'\n'})
	if len(trimmed) == 0 || bytes.IndexByte(trimmed, '\n') >= 0 || bytes.IndexByte(trimmed, '\r') >= 0 {
		return nil, errPersistentWorkerFrame
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var wire []byte
	if frame[len(frame)-1] == '\n' {
		wire = frame
	} else {
		wire = make([]byte, len(trimmed)+1)
		copy(wire, trimmed)
		wire[len(trimmed)] = '\n'
	}

	// Queue-cancellable serialization: waiting callers abort cleanly on ctx.Done() or Close().
	select {
	case <-s.closedCh:
		return nil, errPersistentWorkerClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	}

	if s.gate != nil && s.gate.EditionEnabled != nil && !s.gate.EditionEnabled() {
		s.mu.Lock()
		s.stopTimerLocked()
		stale := s.proc
		s.proc = nil
		s.attestation = PersistentWorkerAttestation{}
		s.activeVersionDir = ""
		s.mu.Unlock()
		if stale != nil {
			stale.stop(true)
		}
		return nil, errors.New("api persistent worker unavailable or disabled")
	}

	targetDir := s.versionDir
	if s.gate == nil && s.resolveVersionDir != nil {
		resolved, ok := s.resolveVersionDir()
		if !ok || strings.TrimSpace(resolved) == "" {
			s.mu.Lock()
			s.stopTimerLocked()
			stale := s.proc
			s.proc = nil
			s.attestation = PersistentWorkerAttestation{}
			s.activeVersionDir = ""
			s.mu.Unlock()
			if stale != nil {
				stale.stop(true)
			}
			return nil, errors.New("api persistent worker unavailable or disabled")
		}
		targetDir = strings.TrimSpace(resolved)
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errPersistentWorkerClosed
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	var stale *liveWorkerProcess
	proc := s.proc
	att := s.attestation
	activeDir := s.activeVersionDir
	s.mu.Unlock()

	if proc != nil {
		valid := proc.alive()
		if valid {
			if s.gate != nil {
				valid = att.Recheck != nil && att.Recheck()
			} else {
				valid = activeDir == targetDir
				if valid && s.spawnForTest == nil {
					valid = fingerprintUnchanged(proc.manifest) && fingerprintUnchanged(proc.binary)
				}
			}
		}
		if !valid {
			stale = proc
			s.mu.Lock()
			if s.proc == proc {
				s.proc = nil
				s.attestation = PersistentWorkerAttestation{}
				s.activeVersionDir = ""
				s.stopTimerLocked()
			}
			s.mu.Unlock()
			proc = nil
		}
	}

	if stale != nil {
		stale.stop(true)
	}
	if proc != nil {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, errPersistentWorkerClosed
		}
		if s.proc != proc {
			proc = nil
		}
		s.mu.Unlock()
	}
	if proc == nil {
		var (
			spawned *liveWorkerProcess
			fresh   PersistentWorkerAttestation
			err     error
		)
		if s.gate != nil {
			var ok bool
			fresh, ok = s.gate.VerifyFresh()
			if !ok {
				return nil, errors.New("api persistent worker attestation failed")
			}
			spawned, err = s.spawnAttested(fresh)
			targetDir = fresh.VersionDir
		} else {
			spawned, err = s.verifyAndSpawn(targetDir)
		}
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			spawned.stop(true)
			return nil, errPersistentWorkerClosed
		}
		s.proc = spawned
		s.attestation = fresh
		s.activeVersionDir = targetDir
		proc = spawned
		s.mu.Unlock()
	}

	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	stopKill := context.AfterFunc(runCtx, func() {
		proc.closeStdin()
		proc.killProcess()
		proc.closeStdout()
	})

	if _, err := proc.stdin.Write(wire); err != nil {
		stopKill()
		s.detachProc(proc)
		proc.stop(true)
		if runCtx.Err() != nil {
			return nil, runCtx.Err()
		}
		return nil, err
	}

	line, err := readBoundedNDJSONLine(proc.reader, maxPersistentWorkerFrameBytes)
	cancelled := !stopKill()
	if err != nil || cancelled || runCtx.Err() != nil {
		s.detachProc(proc)
		proc.stop(true)
		s.mu.Lock()
		isClosed := s.closed
		s.mu.Unlock()
		if isClosed {
			return nil, errPersistentWorkerClosed
		}
		if runCtx.Err() != nil {
			return nil, runCtx.Err()
		}
		if err != nil {
			return nil, err
		}
		return nil, context.DeadlineExceeded
	}

	s.mu.Lock()
	if s.closed {
		s.proc = nil
		s.mu.Unlock()
		proc.stop(false)
		return nil, errPersistentWorkerClosed
	}
	s.armIdleLocked()
	s.mu.Unlock()
	return line, nil
}

func readBoundedNDJSONLine(r *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(out)+len(frag) > limit {
			return nil, errPersistentWorkerOversized
		}
		out = append(out, frag...)
		if err == nil {
			return out, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return nil, err
	}
}

func (s *PersistentPackageWorkerSession) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.closedCh)
	s.stopTimerLocked()
	proc := s.proc
	s.proc = nil
	s.attestation = PersistentWorkerAttestation{}
	s.activeVersionDir = ""
	s.mu.Unlock()
	if proc != nil {
		proc.stop(false)
	}
	return nil
}
