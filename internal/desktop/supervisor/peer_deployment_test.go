package supervisor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func peerFixture(t *testing.T, f *fixtureSupervisor) PeerDeployment {
	t.Helper()
	desktop := rawJoin(f.root, "bundle/Otto")
	body := []byte("finished private desktop, never executed")
	if err := os.WriteFile(desktop, body, 0755); err != nil {
		t.Fatal(err)
	}
	var daemon string
	for _, a := range f.options.Artifacts {
		if a.Path == "ottod" {
			daemon = a.SHA256
		}
	}
	return PeerDeployment{Desktop: PeerArtifact{Path: desktop, SHA256: digest(body)}, Daemon: PeerArtifact{Path: rawJoin(f.options.DataDir, "bin/current/ottod"), SHA256: daemon}, SocketPath: rawJoin(f.options.DataDir, "desktop-ipc/host.sock"), AllowWailsNativeOrigin: true}
}
func peerService(t *testing.T, f *fixtureSupervisor, p PeerDeployment) *Service {
	t.Helper()
	o := f.options
	o.UID = uint32(os.Getuid())
	o.Peer = &p
	s, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := s.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return s
}
func TestPeerDeploymentGenerationAndImmutablePlan(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	s := peerService(t, f, p)
	if s.set.id == f.s.set.id {
		t.Fatal("desktop admission identity absent from deployment")
	}
	same := peerService(t, f, p)
	if same.set.id != s.set.id {
		t.Fatal("stable peer plan changed generation")
	}
	changed := p
	changed.SocketPath += ".new"
	if peerService(t, f, changed).set.id == s.set.id {
		t.Fatal("socket change ignored")
	}
	changed = p
	changed.AllowWailsNativeOrigin = false
	if peerService(t, f, changed).set.id == s.set.id {
		t.Fatal("CORS change ignored")
	}
	body := []byte("native-only update; helper and UI unchanged")
	if e := os.WriteFile(p.Desktop.Path, body, 0755); e != nil {
		t.Fatal(e)
	}
	changed = p
	changed.Desktop.SHA256 = digest(body)
	if peerService(t, f, changed).set.id == s.set.id {
		t.Fatal("native-only update ignored")
	}
	bad := p
	bad.Daemon.Path = rawJoin(f.root, "bundle/ottod")
	o := f.options
	o.Peer = &bad
	if got, e := New(context.Background(), o); e == nil {
		got.Close(context.Background())
		t.Fatal("bundled instead of deployed daemon accepted")
	}
}
func TestPeerDeploymentReceiptPlistAndDecoder(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	s := peerService(t, f, p)
	_, tx, e := s.installSet(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if e = tx.commit(); e != nil {
		t.Fatal(e)
	}
	descriptor := rawJoin(f.options.DataDir, "bin/current/desktop-peer.json")
	st, e := os.Stat(descriptor)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("private descriptor", st, e)
	}
	got, e := ReadPeerDeployment(descriptor, uint32(os.Getuid()))
	if e != nil || got != p {
		t.Fatal("descriptor roundtrip", got, e)
	}
	raw, e := os.ReadFile(plistPath(s.options))
	if e != nil {
		t.Fatal(e)
	}
	canonical, e := filepath.EvalSymlinks(descriptor)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(raw), "OTTO_DESKTOP_PEER_DESCRIPTOR") || !strings.Contains(string(raw), canonical) {
		t.Fatal("plist does not bind immutable descriptor")
	}
	if needed, e := s.needsInstall(); e != nil || needed {
		t.Fatal("unchanged deployment requires reload", needed, e)
	}
	if e = os.WriteFile(plistPath(s.options), []byte("changed owned plist"), 0600); e != nil {
		t.Fatal(e)
	}
	if needed, e := s.needsInstall(); e != nil || !needed {
		t.Fatal("changed plist was ignored", needed, e)
	}
	if e = os.Chmod(descriptor, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = ReadPeerDeployment(descriptor, uint32(os.Getuid())); e == nil {
		t.Fatal("public descriptor accepted")
	}
	if e = os.Chmod(descriptor, 0600); e != nil {
		t.Fatal(e)
	}
	raw, e = os.ReadFile(descriptor)
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e = json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e)
	}
	v["unexpected"] = true
	raw, _ = json.Marshal(v)
	if e = os.WriteFile(descriptor, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = ReadPeerDeployment(descriptor, uint32(os.Getuid())); e == nil {
		t.Fatal("unknown descriptor field accepted")
	}
	if e = s.verifyGeneration(filepath.Dir(canonical), s.set.id); e == nil {
		t.Fatal("mutated generation descriptor accepted")
	}
}
func TestPeerDeploymentHostCopiesSameBundlePlan(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	b, e := AssociateBundle(p.Desktop.Path, f.options.Artifacts)
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewHost(context.Background(), HostOptions{Bundle: b, Home: f.options.Home, DataDir: f.options.DataDir, LogDir: f.options.LogDir, Label: f.options.Label, APIOrigin: f.options.APIOrigin, AppVersion: f.options.AppVersion, UID: uint32(os.Getuid()), Commands: f.options.Commands, Clock: f.options.Clock, Peer: &p})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close(context.Background())
	want := p
	p.SocketPath = "mutated"
	got, ok := h.PeerDeployment()
	if !ok || got != want {
		t.Fatal("host lost captured plan", got, ok)
	}
	got.SocketPath = "mutated copy"
	again, _ := h.PeerDeployment()
	if again != want {
		t.Fatal("host returned mutable authority")
	}
	if h.GenerationID() == "" {
		t.Fatal("missing generation identity")
	}
	if _, ok := fixtureHost(t, f).PeerDeployment(); ok {
		t.Fatal("standalone host invented peer")
	}
}

func TestPeerDeploymentRollbackRestoresDescriptorWithCurrent(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	old := peerService(t, f, p)
	_, tx, e := old.installSet(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if e = tx.commit(); e != nil {
		t.Fatal(e)
	}
	changed := p
	changed.SocketPath += ".replacement"
	next := peerService(t, f, changed)
	_, tx, e = next.installSet(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if e = next.rollbackDeployment(context.Background(), tx); e != nil {
		t.Fatal(e)
	}
	descriptor := rawJoin(f.options.DataDir, "bin/current/desktop-peer.json")
	restored, e := ReadPeerDeployment(descriptor, uint32(os.Getuid()))
	if e != nil || restored != p {
		t.Fatal("rollback mixed peer generation", restored, e)
	}
	if needed, e := old.needsInstall(); e != nil || needed {
		t.Fatal("rollback did not restore plist and generation", needed, e)
	}
}
func TestPeerDeploymentRechecksNativeBytesBeforeInstall(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	s := peerService(t, f, p)
	if e := os.WriteFile(p.Desktop.Path, []byte("replacement after capture"), 0755); e != nil {
		t.Fatal(e)
	}
	if _, tx, e := s.installSet(context.Background()); e == nil {
		tx.commit()
		t.Fatal("changed desktop published as captured peer")
	}
	if _, e := os.Stat(rawJoin(f.options.DataDir, "bin/current")); !os.IsNotExist(e) {
		t.Fatal("changed desktop selected current", e)
	}
}
func TestPeerDeploymentCommandObserver(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	b, e := AssociateBundle(p.Desktop.Path, f.options.Artifacts)
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewHost(context.Background(), HostOptions{Bundle: b, Home: f.options.Home, DataDir: f.options.DataDir, LogDir: f.options.LogDir, Label: f.options.Label, APIOrigin: f.options.APIOrigin, AppVersion: f.options.AppVersion, UID: uint32(os.Getuid()), Commands: f.options.Commands, Clock: f.options.Clock, Peer: &p})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close(context.Background())
	changes, unsubscribe, e := h.SubscribePeerChanges()
	if e != nil {
		t.Fatal(e)
	}
	defer unsubscribe()
	initial := <-changes
	if initial.Epoch != 0 || initial.Deployment != p || initial.GenerationID != h.GenerationID() {
		t.Fatal("initial snapshot", initial)
	}
	// Unbound commands never reached source lifecycle, so must not announce completion.
	if _, e = h.DaemonStart(context.Background()); e == nil {
		t.Fatal("unbound start accepted")
	}
	select {
	case <-changes:
		t.Fatal("unadmitted command signaled")
	default:
	}
	_, _ = bindHost(t, h, &hostEvents{})
	if _, e = h.EnsureAndPublish(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = h.DaemonStart(context.Background()); e != nil {
		t.Fatal(e)
	}
	settled := <-changes
	if settled.Epoch != 2 || settled.Deployment != p {
		t.Fatal("latest completion was lost", settled)
	}
	h.service.commands = CommandRunnerFunc(func(context.Context, ...string) (CommandResult, error) { return CommandResult{}, context.Canceled })
	if _, e = h.DaemonRestart(context.Background()); e == nil {
		t.Fatal("failed command accepted")
	}
	if got := <-changes; got.Epoch != 3 {
		t.Fatal("failed settled command not announced", got)
	}
	unsubscribe()
	unsubscribe()
	if _, ok := <-changes; ok {
		t.Fatal("unsubscribe did not close")
	}
	another, _, e := h.SubscribePeerChanges()
	if e != nil {
		t.Fatal(e)
	}
	<-another
	if e = h.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, ok := <-another; ok {
		t.Fatal("Host.Close left subscriber open")
	}
	if _, _, e = h.SubscribePeerChanges(); e == nil {
		t.Fatal("closed host accepted subscriber")
	}
}

func TestPeerDeploymentRetainsCapturedRawAliases(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	if e := os.MkdirAll(rawJoin(f.root, "resolved/deep"), 0700); e != nil {
		t.Fatal(e)
	}
	alias := rawJoin(f.root, "profile-alias")
	if e := os.Symlink(rawJoin(f.root, "resolved/deep"), alias); e != nil {
		t.Fatal(e)
	}
	f.options.DataDir = alias + "/../profile"
	p := peerFixture(t, f)
	if e := os.Mkdir(rawJoin(f.root, "bundle/deep"), 0700); e != nil {
		t.Fatal(e)
	}
	desktopAlias := rawJoin(f.root, "desktop-alias")
	if e := os.Symlink(rawJoin(f.root, "bundle/deep"), desktopAlias); e != nil {
		t.Fatal(e)
	}
	p.Desktop.Path = desktopAlias + "/../Otto"
	s := peerService(t, f, p)
	_, tx, e := s.installSet(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if e = tx.commit(); e != nil {
		t.Fatal(e)
	}
	got, e := ReadPeerDeployment(rawJoin(f.options.DataDir, "bin/current/desktop-peer.json"), uint32(os.Getuid()))
	if e != nil || got != p {
		t.Fatal("captured aliases changed", got, e)
	}
	if _, e = os.Stat(rawJoin(f.root, "profile")); !os.IsNotExist(e) {
		t.Fatal("lexically cleaned profile created", e)
	}
}
func TestPeerDeploymentStrictFrame(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	p := peerFixture(t, f)
	valid, _ := json.Marshal(peerDescriptor{Schema: 1, UID: uint32(os.Getuid()), Peer: p})
	for _, raw := range []string{
		strings.Replace(string(valid), `"schema":1`, `"schema":2`, 1),
		strings.Replace(string(valid), `"schema":1`, `"schema":1,"schema":1`, 1),
		strings.Replace(string(valid), `"socket_path":`, `"socket_path":null,"omitted_socket_path":`, 1),
		strings.Replace(string(valid), `"allow_wails_native_origin":true`, `"allow_wails_native_origin":1`, 1),
		strings.Replace(string(valid), `"allow_wails_native_origin":true`, `"other":true`, 1),
		strings.Replace(string(valid), `"desktop":{`, `"desktop":{"extra":true,`, 1),
		strings.Replace(string(valid), p.Desktop.SHA256, strings.Repeat("A", 64), 1),
	} {
		if _, e := parsePeerDescriptor([]byte(raw)); e == nil {
			t.Fatal("malformed descriptor accepted")
		}
	}
}
