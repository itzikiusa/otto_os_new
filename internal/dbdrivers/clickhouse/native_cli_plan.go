package clickhouse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"unicode/utf8"

	"otto/internal/dbdrivers/model"
	"otto/internal/ownedcommand"
)

// NativeCLIPlan is an owned preparation/lifetime boundary for the shipped
// native client, not a capability advertisement or alternate credential getter.
// The caller must retain it until Close proves the original child joined.
// Query/config contents are private files and never argv, environment or JSON.
type nativeCLIStreamOwner interface {
	Close(context.Context) error
	Joined() bool
}
type nativeCLIExecutorOwner interface{ Close(context.Context) error }
type nativeCLICloseState struct {
	done chan struct{}
	err  error
}
type NativeCLIPlan struct {
	mu                                         sync.Mutex
	directory, binary, expectedSHA             string
	args                                       []string
	executor                                   nativeCLIExecutorOwner
	stream                                     nativeCLIStreamOwner
	attempted, closing, nativeJoined, terminal bool
	startDone                                  chan struct{}
	closeState                                 *nativeCLICloseState
	closeErr                                   error
	lifecycle                                  model.Config
	security                                   *nativeCLITransportSecurity
	cancel                                     context.CancelFunc
	// A directory removal error follows positive native proof and is terminal.
	// Keeping that diagnostic must not imply an unproved child still exists.
	removeOwned func(string) error
}

func (*NativeCLIPlan) String() string     { return "NativeCLIPlan{private}" }
func (p *NativeCLIPlan) GoString() string { return p.String() }
func (*NativeCLIPlan) MarshalJSON() ([]byte, error) {
	return nil, errors.New("private native client plans are not serializable")
}

// PrepareNativeCLI accepts an already scoped, authorized native configuration
// and validated single query. It does not authorize SQL or read arbitrary files.
// TLS/managed readonly reuse the source native transport policy and owned
// relays. Local schema/template/registry authority is explicit per operation.
func PrepareNativeCLI(parent, binary, expectedSHA string, cfg model.Config, query, id string, settings map[string]string) (*NativeCLIPlan, error) {
	return prepareNativeCLI(parent, binary, expectedSHA, cfg, query, id, settings, NativeCLIAssets{})
}
func PrepareNativeCLIWithAssets(parent, binary, expectedSHA string, cfg model.Config, query, id string, settings map[string]string, assets NativeCLIAssets) (*NativeCLIPlan, error) {
	return prepareNativeCLI(parent, binary, expectedSHA, cfg, query, id, settings, assets)
}
func prepareNativeCLI(parent, binary, expectedSHA string, cfg model.Config, query, id string, settings map[string]string, assets NativeCLIAssets) (*NativeCLIPlan, error) {
	if !filepath.IsAbs(parent) || !filepath.IsAbs(binary) || len(expectedSHA) != 64 || query == "" || id == "" {
		return nil, errors.New("native client requires owned absolute paths, artifact hash, query and identity")
	}
	if _, e := hex.DecodeString(expectedSHA); e != nil {
		return nil, errors.New("invalid native client artifact hash")
	}
	if transportFor(cfg) != transportNative {
		return nil, errors.New("native client requires an explicitly selected native connection")
	}
	if e := nativeCLITransportCheck(cfg); e != nil {
		return nil, e
	}
	if e := cfg.Check(); e != nil {
		return nil, e
	}
	if e := validateNativeCLISettingsWithAssets(settings, assets); e != nil {
		return nil, e
	}
	info, e := os.Lstat(parent)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("native client scratch must be a private nonsymlink directory")
	}
	directory, e := os.MkdirTemp(parent, "native-client-")
	if e != nil {
		return nil, e
	}
	prepared := false
	defer func() {
		if !prepared {
			_ = os.RemoveAll(directory)
		}
	}()
	security, e := prepareNativeCLITransport(cfg)
	if e != nil {
		return nil, e
	}
	var config bytes.Buffer
	config.WriteString("<config>")
	field := func(key, value string) error {
		if !validNativeCLIText(value) {
			return errors.New("invalid XML text")
		}
		config.WriteString("<" + key + ">")
		if e := xml.EscapeText(&config, []byte(value)); e != nil {
			return e
		}
		config.WriteString("</" + key + ">")
		return nil
	}
	user := "default"
	if cfg.User != nil {
		user = *cfg.User
	}
	for _, pair := range [][2]string{{"host", cfg.Host}, {"port", fmt.Sprint(cfg.Port)}, {"user", user}, {"password", stringValue(cfg.Password)}, {"database", stringValue(cfg.Database)}} {
		if e := field(pair[0], pair[1]); e != nil {
			return nil, errors.New("invalid native client connection text")
		}
	}
	if e := security.writeConfig(field); e != nil {
		return nil, e
	}
	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if e := field(key, settings[key]); e != nil {
			return nil, errors.New("invalid native client setting text")
		}
	}
	config.WriteString("</config>")
	configPath, queryPath := filepath.Join(directory, "client.xml"), filepath.Join(directory, "query.sql")
	if e = os.WriteFile(configPath, config.Bytes(), 0600); e != nil {
		return nil, e
	}
	if e = os.WriteFile(queryPath, []byte(query), 0600); e != nil {
		return nil, e
	}
	prepared = true
	return &NativeCLIPlan{directory: directory, binary: binary, expectedSHA: expectedSHA, security: security, lifecycle: model.Config{Lifecycle: cfg.Lifecycle}, args: []string{"client", "--config-file", configPath, "--queries-file", queryPath, "--query_id", id, "--history_file", os.DevNull, "--no-warnings", "--no-server-client-version-message"}}, nil
}
func validNativeCLIText(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if !(r == 9 || r == 10 || r == 13 || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF) {
			return false
		}
	}
	return true
}
func validateNativeCLISettings(settings map[string]string) error {
	return validateNativeCLISettingsWithAssets(settings, NativeCLIAssets{})
}

// Start admits exactly one original attempt, including setup failures. No mutex
// is held over hashing or spawn; Close fences admission and awaits this attempt.
func (p *NativeCLIPlan) Start(ctx context.Context) (*ownedcommand.Stream, error) {
	if ctx == nil {
		return nil, errors.New("native client context is required")
	}
	p.mu.Lock()
	if p.attempted || p.closing {
		p.mu.Unlock()
		return nil, errors.New("native client plan is already attempted or closing")
	}
	p.attempted = true
	p.startDone = make(chan struct{})
	done := p.startDone
	p.mu.Unlock()
	defer close(done)
	if e := p.lifecycle.Check(); e != nil {
		return nil, e
	}
	life, cancel := p.lifecycle.Context(ctx)
	p.mu.Lock()
	p.cancel = cancel
	closing := p.closing
	p.mu.Unlock()
	if closing {
		cancel()
	}
	success := false
	defer func() {
		if !success {
			cancel()
		}
	}()
	if e := verifyNativeCLIArtifact(life, p.binary, p.expectedSHA); e != nil {
		return nil, e
	}
	if p.security != nil {
		if e := p.security.beforeStart(life, filepath.Join(p.directory, "client.xml")); e != nil {
			return nil, e
		}
	}
	executor, e := ownedcommand.NewExecutor(life, ownedcommand.ExecutorOptions{Environment: []string{"HOME=" + p.directory, "TMPDIR=" + p.directory + string(os.PathSeparator), "PATH=", "LANG=C.UTF-8"}, TempDir: p.directory})
	if e != nil {
		return nil, e
	}
	p.mu.Lock()
	p.executor = executor
	p.mu.Unlock()
	stream, e := executor.StartStream(life, ownedcommand.Command{Program: p.binary, Args: append([]string{}, p.args...), Dir: p.directory})
	if e != nil {
		return nil, e
	}
	p.mu.Lock()
	p.stream = stream
	p.mu.Unlock()
	success = true
	return stream, nil
}

// Nonblocking/no-follow open refuses FIFO/device/symlink inputs before reading.
// fstat validates the retained descriptor; the finite original size bounds the
// hash even if the file grows. Cancellation closes that same original file.
func verifyNativeCLIArtifact(ctx context.Context, path, expected string) error {
	observed, err := nativeCLIArtifactDigest(ctx, path)
	if err != nil {
		return err
	}
	if observed != expected {
		return errors.New("selected native client artifact changed")
	}
	return nil
}

func nativeCLIArtifactDigest(ctx context.Context, path string) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	file, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return "", e
	}
	defer file.Close()
	info, e := file.Stat()
	if e != nil {
		return "", e
	}
	const maximumArtifactSize int64 = 2 << 30
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Size() <= 0 || info.Size() > maximumArtifactSize {
		return "", errors.New("native client artifact must be a finite regular executable")
	}
	joinCallback := nativeCLICancelCallback(ctx, func() { _ = file.Close() })
	defer joinCallback()
	digest := sha256.New()
	n, e := io.Copy(digest, io.LimitReader(file, info.Size()+1))
	if ce := ctx.Err(); ce != nil {
		return "", ce
	}
	if e != nil {
		return "", e
	}
	after, e := file.Stat()
	if e != nil {
		return "", e
	}
	if n != info.Size() || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return "", errors.New("selected native client artifact changed")
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// Joined reports only positive original child/executor proof. Terminal file
// cleanup diagnostics are reported separately by Close after this becomes true.
func (p *NativeCLIPlan) Joined() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.nativeJoined }

// Close coalesces concurrent waiters onto one retained original-owner attempt.
// Caller expiry only stops that waiter; it never abandons or replaces the worker.
// A failed native proof may be retried by a later Close on this same plan.
func (p *NativeCLIPlan) Close(ctx context.Context) error {
	if ctx == nil {
		return errors.New("native client close context is required")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	p.mu.Lock()
	p.closing = true
	if p.terminal {
		e := p.closeErr
		p.mu.Unlock()
		return e
	}
	if p.closeState == nil {
		p.closeState = &nativeCLICloseState{done: make(chan struct{})}
		go p.closeAttempt(p.startDone, p.closeState)
	}
	attempt, cancel := p.closeState, p.cancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-attempt.done:
		return attempt.err
	}
}
func (p *NativeCLIPlan) closeAttempt(startDone chan struct{}, attempt *nativeCLICloseState) {
	if startDone != nil {
		<-startDone
	}
	p.mu.Lock()
	cancel, stream, executor := p.cancel, p.stream, p.executor
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var e error
	if stream != nil {
		e = stream.Close(context.Background())
		if e == nil && !stream.Joined() {
			e = errors.New("native client ownership remains unproved")
		}
	}
	if e == nil && executor != nil {
		e = executor.Close(context.Background())
	}
	if e == nil && p.security != nil {
		e = p.security.Close(context.Background())
	}
	joined := e == nil
	if joined {
		p.mu.Lock()
		p.nativeJoined = true
		p.mu.Unlock()
		remove := p.removeOwned
		if remove == nil {
			remove = os.RemoveAll
		}
		if re := remove(p.directory); re != nil {
			e = fmt.Errorf("native client joined; retained private artifact cleanup: %w", re)
		}
	}
	p.mu.Lock()
	p.closeErr = e
	p.terminal = joined
	// Original waiters retain done; a later call may retry only a failed proof.
	if !joined {
		p.closeState = nil
	}
	attempt.err = e
	close(attempt.done)
	p.mu.Unlock()
}
