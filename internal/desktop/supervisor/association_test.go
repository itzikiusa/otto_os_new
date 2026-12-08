package supervisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/desktop/bridge"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
)

func associatedBundle(t *testing.T, f *fixtureSupervisor) *Bundle {
	t.Helper()
	desktop := filepath.Join(f.root, "bundle", "Otto")
	if err := os.WriteFile(desktop, []byte("private desktop fixture; never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	b, err := AssociateBundle(desktop, f.options.Artifacts)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestBundleAssociationRequiresExactCapturedBuddyAndWholeSet(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	b := associatedBundle(t, f)
	if b.DaemonPath() != filepath.Join(f.root, "bundle", "ottod") {
		t.Fatal("source sibling buddy selection drift")
	}
	if err := b.Verify(); err != nil {
		t.Fatal(err)
	}
	files := b.Artifacts()
	files[0].SHA256 = "changed"
	if err := b.Verify(); err != nil {
		t.Fatal("caller mutation changed captured bundle", err)
	}
	other := filepath.Join(t.TempDir(), "ottod")
	raw := []byte("different but independently valid fixture")
	if err := os.WriteFile(other, raw, 0755); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(raw)
	wrong := append([]Artifact(nil), f.options.Artifacts...)
	for i := range wrong {
		if wrong[i].Path == "ottod" {
			wrong[i].Source = other
			wrong[i].SHA256 = hex.EncodeToString(hash[:])
		}
	}
	if _, err := AssociateBundle(filepath.Join(f.root, "bundle", "Otto"), wrong); err == nil {
		t.Fatal("unrelated same-name daemon accepted as captured desktop buddy")
	}
	if _, err := AssociateBundle("relative/Otto", f.options.Artifacts); err == nil {
		t.Fatal("relative executable accepted")
	}
	if _, err := AssociateBundle(filepath.Join(f.root, "bundle", "Otto"), f.options.Artifacts[:1]); err == nil {
		t.Fatal("partial helper/UI set accepted")
	}
	if err := os.WriteFile(b.DaemonPath(), []byte("changed after association"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := b.Verify(); err == nil {
		t.Fatal("changed buddy metadata silently trusted")
	}
}

type hostEvents struct {
	mu      sync.Mutex
	events  []string
	reports []bridge.DaemonReport
	entered chan struct{}
	release chan struct{}
}

func (s *hostEvents) Deliver(ctx context.Context, _ bridge.EventTarget, name string, raw json.RawMessage) error {
	if s.entered != nil {
		close(s.entered)
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var r bridge.DaemonReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, name)
	s.reports = append(s.reports, r)
	return nil
}
func bindHost(t *testing.T, h *Host, sink bridge.EventSink) (*bridge.Transport, bridge.NativeFrame) {
	t.Helper()
	transport := bridge.NewTransport(bridge.Services{Daemon: h})
	generation, err := transport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.BindEvents(bridge.NewEventRouter(transport, sink)); err != nil {
		t.Fatal(err)
	}
	return transport, bridge.NativeFrame{ViewID: 1, Generation: generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
}
func fixtureHost(t *testing.T, f *fixtureSupervisor) *Host {
	t.Helper()
	h, err := NewHost(context.Background(), HostOptions{Bundle: associatedBundle(t, f), Home: f.options.Home, DataDir: f.options.DataDir, LogDir: f.options.LogDir, Label: f.options.Label, APIOrigin: f.options.APIOrigin, AppVersion: f.options.AppVersion, UID: f.options.UID, Commands: f.options.Commands, Clock: f.options.Clock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := h.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return h
}
func TestInstalledHostDoesNotActUntilActualEventBindingAndDelegatesFourSourceCommands(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	h := fixtureHost(t, f)
	if _, err := h.DaemonStatus(context.Background()); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal("unbound native host reported available", err)
	}
	f.callsMu.Lock()
	if len(f.calls) != 0 {
		t.Fatal("constructor/admission invoked launchctl")
	}
	f.callsMu.Unlock()
	if _, err := os.Stat(f.options.DataDir); !os.IsNotExist(err) {
		t.Fatal("constructor installed profile state")
	}
	sink := &hostEvents{}
	bindHost(t, h, sink)
	status, err := h.DaemonStatus(context.Background())
	if err != nil || !status.Healthy || status.Installed {
		t.Fatal(status, err)
	}
	if _, err = h.DaemonInstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if report, err := h.DaemonStart(context.Background()); err != nil || !report.Healthy || !report.Installed {
		t.Fatal(report, err)
	}
	if result, err := h.DaemonRestart(context.Background()); err != nil || result != "restarted" {
		t.Fatal(result, err)
	}
	sink.mu.Lock()
	if !reflect.DeepEqual(sink.events, []string{"otto://daemon-state"}) || len(sink.reports) != 1 || !sink.reports[0].Healthy {
		t.Fatal(sink.events, sink.reports)
	}
	sink.mu.Unlock()
	f.callsMu.Lock()
	calls := len(f.calls)
	f.callsMu.Unlock()
	if err = h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.callsMu.Lock()
	if len(f.calls) != calls {
		t.Fatal("shell closure stopped/restarted installed job")
	}
	f.callsMu.Unlock()
	if _, err = h.DaemonStatus(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed host admitted command", err)
	}
}
func TestInstalledHostEventBindingIdentityAndCloseJoinsActualPublication(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	h := fixtureHost(t, f)
	if err := h.BindEvents(nil); err == nil {
		t.Fatal("missing event router accepted")
	}
	sink := &hostEvents{entered: make(chan struct{}), release: make(chan struct{})}
	bindHost(t, h, sink)
	other := bridge.NewEventRouter(bridge.NewTransport(bridge.Services{}), &hostEvents{})
	if err := h.BindEvents(other); err == nil {
		t.Fatal("active native event owner replaced")
	}
	done := make(chan error, 1)
	go func() { _, err := h.EnsureAndPublish(context.Background()); done <- err }()
	select {
	case <-sink.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual publication not reached")
	}
	if err := h.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close did not join publishing work")
	}
	if err := h.BindEvents(other); !errors.Is(err, ErrClosed) {
		t.Fatal("closed owner rebound", err)
	}
}

func TestInstalledHostActualBridgeDispatchAllFourAndStaleCallerDenied(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	h := fixtureHost(t, f)
	transport, frame := bindHost(t, h, &hostEvents{})
	for _, command := range []string{"daemon_status", "daemon_install", "daemon_start", "daemon_restart"} {
		raw, err := transport.Dispatch(context.Background(), frame, bridge.Request{Command: command, Args: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(command, err)
		}
		if command == "daemon_status" || command == "daemon_start" {
			var r bridge.DaemonReport
			if err = json.Unmarshal(raw, &r); err != nil || !r.Healthy || r.AppVersion != "fixture" || r.DaemonVersion == nil || *r.DaemonVersion != "fixture" {
				t.Fatal(command, r, err)
			}
		} else {
			var result string
			if err = json.Unmarshal(raw, &result); err != nil || result == "" {
				t.Fatal(command, result, err)
			}
		}
	}
	f.callsMu.Lock()
	before := len(f.calls)
	f.callsMu.Unlock()
	remote := frame
	remote.URL = "https://untrusted.example/"
	remote.Origin = "https://untrusted.example"
	if _, err := transport.Dispatch(context.Background(), remote, bridge.Request{Command: "daemon_restart", Args: json.RawMessage(`{}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("remote caller reached launchd", err)
	}
	transport.DetachView(frame.ViewID, frame.Generation)
	if _, err := transport.AttachView(frame.ViewID, bridge.View{Label: "main", Origin: "wails://wails"}); err != nil {
		t.Fatal(err)
	}
	if _, err := transport.Dispatch(context.Background(), frame, bridge.Request{Command: "daemon_install", Args: json.RawMessage(`{}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("stale document reached installation", err)
	}
	f.callsMu.Lock()
	defer f.callsMu.Unlock()
	if len(f.calls) != before {
		t.Fatal("unauthorized caller caused command effect")
	}
}

func TestCapturedDesktopAliasKeepsSourceSiblingSelection(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	physical := filepath.Join(t.TempDir(), "real-desktop")
	if err := os.WriteFile(physical, []byte("private executable fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	captured := filepath.Join(f.root, "bundle", "Otto")
	if err := os.Symlink(physical, captured); err != nil {
		t.Fatal(err)
	}
	b, err := AssociateBundle(captured, f.options.Artifacts)
	if err != nil || b.DaemonPath() != filepath.Join(f.root, "bundle", "ottod") {
		t.Fatal("source current-executable path chooses its sibling without reading desktop bytes", err)
	}
}
