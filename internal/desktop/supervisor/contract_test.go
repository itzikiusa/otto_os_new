package supervisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
)

func TestSourceRecoveryAndRestartDiagnosis(t *testing.T) {
	for _, v := range []struct {
		needs, failed, healthy, loaded bool
		want                           recovery
	}{
		{false, false, false, true, waitForBoot}, {false, false, true, true, healthy},
		{false, false, false, false, install}, {true, false, true, true, install},
		{false, true, true, true, healthy}, {false, true, false, true, waitForBoot},
	} {
		var err error
		if v.failed {
			err = errors.New("comparison failed")
		}
		if got := recoveryPlan(v.needs, err, v.healthy, v.loaded); got != v.want {
			t.Fatalf("%+v: got%v", v, got)
		}
	}
	message := notAnsweringDetail(40 * time.Second)
	if !strings.Contains(message, "40 s") || !strings.Contains(message, "Restart daemon") {
		t.Fatal(message)
	}
}
func TestActualPrivateHealthAndStrictMetadata(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusNoContent
	version := `{"version":"fixture-version"}`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/health":
			w.WriteHeader(status)
		case "/api/v1/meta":
			fmt.Fprint(w, version)
		default:
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	client, err := NewHealthClient(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if !client.Health(context.Background()) {
		t.Fatal("source accepts any successful health status")
	}
	if got := client.Version(context.Background()); got == nil || *got != "fixture-version" {
		t.Fatal(got)
	}
	for _, raw := range []string{`{"version":7}`, `{"version":null}`, `{"other":"x"}`, `{"version":"\ud800"}`, `not JSON`} {
		mu.Lock()
		version = raw
		mu.Unlock()
		if got := client.Version(context.Background()); got != nil {
			t.Fatal("invalid source metadata accepted", raw, got)
		}
	}
	mu.Lock()
	status = 503
	mu.Unlock()
	if client.Health(context.Background()) {
		t.Fatal("failed health response accepted")
	}
	for _, origin := range []string{"https://example.com", "http://localhost:7700", "http://127.0.0.1:7700/path", "http://u:p@127.0.0.1:7700"} {
		if c, e := NewHealthClient(origin); e == nil {
			c.CloseIdleConnections()
			t.Fatal("non-owned literal origin accepted", origin)
		}
	}
}

type fixtureClock struct {
	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
}

func (c *fixtureClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fixtureClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.waits = append(c.waits, d)
	c.mu.Unlock()
	return nil
}

type fixtureSupervisor struct {
	s       *Service
	options Options
	root    string
	callsMu sync.Mutex
	calls   [][]string
	reports []bridge.DaemonReport
}

func newFixtureSupervisor(t *testing.T, version string) *fixtureSupervisor {
	t.Helper()
	root := t.TempDir()
	f := &fixtureSupervisor{root: root}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/meta" {
			fmt.Fprintf(w, `{"version":%q}`, version)
		} else {
			w.WriteHeader(200)
		}
	}))
	t.Cleanup(peer.Close)
	f.options = Options{Home: filepath.Join(root, "home"), DataDir: filepath.Join(root, "data"), LogDir: filepath.Join(root, "logs"), Label: "com.otto.fixture.supervisor", UID: 501, APIOrigin: peer.URL, AppVersion: version, Clock: &fixtureClock{now: time.Unix(1, 0)}, Publish: func(_ context.Context, r bridge.DaemonReport) error {
		f.callsMu.Lock()
		defer f.callsMu.Unlock()
		f.reports = append(f.reports, r)
		return nil
	}}
	f.options.Commands = CommandRunnerFunc(func(_ context.Context, args ...string) (CommandResult, error) {
		f.callsMu.Lock()
		defer f.callsMu.Unlock()
		f.calls = append(f.calls, append([]string(nil), args...))
		return CommandResult{Success: true}, nil
	})
	for _, v := range []struct {
		path, content string
		mode          os.FileMode
	}{{"ottod", "synthetic daemon " + version, 0755}, {"otto-sql-ast", "synthetic helper " + version, 0755}, {"ui/index.html", "<html>synthetic " + version + "</html>", 0644}, {"ui/assets/lazy.js", "// synthetic lazy " + version, 0644}} {
		src := filepath.Join(root, "bundle", v.path)
		if err := os.MkdirAll(filepath.Dir(src), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src, []byte(v.content), v.mode); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256([]byte(v.content))
		f.options.Artifacts = append(f.options.Artifacts, Artifact{Source: src, Path: v.path, SHA256: hex.EncodeToString(hash[:]), Mode: v.mode})
	}
	var err error
	f.s, err = New(context.Background(), f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := f.s.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return f
}
func TestConstructorDoesNotInstallOrRunCommands(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	if _, err := os.Stat(f.options.DataDir); !os.IsNotExist(err) {
		t.Fatal("constructor touched profile", err)
	}
	if len(f.calls) != 0 {
		t.Fatal("constructor ran launchctl", f.calls)
	}
	var _ bridge.DaemonService = f.s
	for _, mutate := range []func(*Options){func(o *Options) { o.Home = "" }, func(o *Options) { o.DataDir = "" }, func(o *Options) { o.APIOrigin = "http://192.0.2.1:7700" }, func(o *Options) { o.Label = "" }, func(o *Options) { o.Publish = nil }, func(o *Options) { o.Artifacts = nil }} {
		o := f.options
		mutate(&o)
		if s, err := New(context.Background(), o); err == nil {
			s.Close(context.Background())
			t.Fatal("incomplete deployment accepted")
		}
	}
	if _, err := New(nil, f.options); err == nil {
		t.Fatal("nil lifetime accepted")
	}
}
func TestInstalledSetUsesOneCanonicalGenerationAndPreservesPrevious(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(f.options.DataDir, "bin")
	active, err := filepath.EvalSymlinks(filepath.Join(bin, "current"))
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(bin, "ottod")
	old, err := os.Stat(installed)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range f.options.Artifacts {
		raw, err := os.ReadFile(filepath.Join(active, v.Path))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != v.SHA256 {
			t.Fatal("mixed/changed generation", v.Path)
		}
		info, err := os.Stat(filepath.Join(active, v.Path))
		if err != nil || info.Mode().Perm() != v.Mode {
			t.Fatal("artifact mode", info, err)
		}
	}
	if info, err := os.Stat(active); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("generation mode", info, err)
	}
	plistPath := filepath.Join(f.options.Home, "Library/LaunchAgents", f.options.Label+".plist")
	plist, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"ProcessType", "Interactive", "ExitTimeOut", "30", filepath.Join(active, "ottod"), filepath.Join(active, "otto-sql-ast"), filepath.Join(active, "ui"), "encrypted"} {
		if !strings.Contains(string(plist), value) {
			t.Fatal("source plist/canonical generation missing", value, string(plist))
		}
	}
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(bin, "ottod.prev")); !os.IsNotExist(err) {
		t.Fatal("identical reinstall fabricated previous", err)
	}
	// A real update keeps a complete prior generation and fresh daemon inode.
	for i := range f.options.Artifacts {
		v := &f.options.Artifacts[i]
		raw := []byte("v2 " + v.Path)
		if err := os.WriteFile(v.Source, raw, v.Mode); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		v.SHA256 = hex.EncodeToString(sum[:])
	}
	second, err := New(context.Background(), f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close(context.Background())
	if _, err := second.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	now, err := os.Stat(installed)
	if err != nil || os.SameFile(old, now) {
		t.Fatal("daemon inode rewritten/reused", err)
	}
	prior, err := filepath.EvalSymlinks(filepath.Join(bin, "ottod.prev"))
	if err != nil || prior != filepath.Join(active, "ottod") {
		t.Fatal("previous generation lost", prior, err)
	}
	previous, err := os.ReadFile(prior)
	if err != nil || string(previous) != "synthetic daemon v1" {
		t.Fatal(string(previous), err)
	}
	if _, err := second.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	priorAgain, _ := filepath.EvalSymlinks(filepath.Join(bin, "ottod.prev"))
	if priorAgain != prior {
		t.Fatal("identical reinstall changed rollback copy")
	}
}

func TestFailedInitialBootstrapLeavesNoActiveAliasOrPlist(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	f.s.commands = CommandRunnerFunc(func(_ context.Context, args ...string) (CommandResult, error) {
		if args[0] == "bootstrap" {
			return CommandResult{Stderr: "synthetic bootstrap failure"}, nil
		}
		return CommandResult{Success: true}, nil
	})
	if _, err := f.s.DaemonInstall(context.Background()); err == nil {
		t.Fatal("bootstrap failure reported success")
	}
	for _, p := range []string{rawJoin(f.options.DataDir, "bin/current"), rawJoin(f.options.DataDir, "bin/ottod"), plistPath(f.options)} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatal("failed first deployment left active state", p, err)
		}
	}
}
func TestPendingJournalRecoveredBeforeHealthyStart(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	if _, err := f.s.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	bin := rawJoin(f.options.DataDir, "bin")
	oldCurrent, err := os.Readlink(filepath.Join(bin, "current"))
	if err != nil {
		t.Fatal(err)
	}
	oldPlist, err := os.ReadFile(plistPath(f.options))
	if err != nil {
		t.Fatal(err)
	}
	interrupted := append(append([]byte(nil), oldPlist...), []byte("<!-- private crash fixture -->")...)
	transaction := &deployment{s: f.s, bin: bin, j: deploymentJournal{Schema: 1, Label: f.options.Label, UID: f.options.UID, Plist: plistPath(f.options), OldCurrent: oldCurrent, OldAlias: "current/ottod", NewCurrent: oldCurrent, OldPlist: oldPlist, NewPlist: interrupted, OldPlistPresent: true}}
	if err = transaction.save("plist-updated"); err != nil {
		t.Fatal(err)
	}
	if err = atomicWrite(plistPath(f.options), interrupted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.EnsureAndPublish(context.Background()); err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(plistPath(f.options))
	if err != nil || string(restored) != string(oldPlist) {
		t.Fatal("healthy status bypassed unfinished deployment recovery", err)
	}
	if _, err = os.Stat(filepath.Join(bin, "deployment.json")); !os.IsNotExist(err) {
		t.Fatal("pending journal survived recovery", err)
	}
}
func TestCloseCancelsActualProbeAndNeverStopsInstalledDaemon(t *testing.T) {
	f := newFixtureSupervisor(t, "v1")
	entered, peerDone := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(peerDone) }))
	defer peer.Close()
	options := f.options
	options.APIOrigin = peer.URL
	service, err := New(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, err := service.DaemonStatus(context.Background()); finished <- err }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("actual private health request did not start")
	}
	deadline, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = service.Close(deadline); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	default:
		t.Fatal("probe survived Close")
	}
	select {
	case <-peerDone:
	case <-time.After(time.Second):
		t.Fatal("HTTP probe context survived Close")
	}
	if len(f.calls) != 0 {
		t.Fatal("Close issued daemon commands", f.calls)
	}
	if _, err = service.DaemonStatus(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed supervisor admitted work", err)
	}
}
