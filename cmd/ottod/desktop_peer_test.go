//go:build darwin || linux

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/daemon"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/desktopipc"
)

func peerFixtureHash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func daemonPeerFixture(t *testing.T, allowNativeOrigin bool) (string, supervisor.PeerDeployment, string) {
	t.Helper()
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle")
	if e := os.MkdirAll(filepath.Join(bundle, "ui"), 0700); e != nil {
		t.Fatal(e)
	}
	hash := func(body string) string { return peerFixtureHash([]byte(body)) }
	desktop := filepath.Join(bundle, "Otto")
	if e := os.WriteFile(desktop, []byte("private native fixture, never executed"), 0755); e != nil {
		t.Fatal(e)
	}
	files := []supervisor.Artifact{}
	for _, v := range []struct {
		name, body string
		mode       os.FileMode
	}{{"ottod", "private daemon fixture, never executed", 0755}, {"otto-sql-ast", "private SQL fixture, never executed", 0755}, {"ui/index.html", "<html>private UI</html>", 0644}} {
		path := filepath.Join(bundle, v.name)
		if e := os.WriteFile(path, []byte(v.body), v.mode); e != nil {
			t.Fatal(e)
		}
		files = append(files, supervisor.Artifact{Source: path, Path: v.name, SHA256: hash(v.body), Mode: v.mode})
	}
	data := filepath.Join(root, "data")
	peer := supervisor.PeerDeployment{Desktop: supervisor.PeerArtifact{Path: desktop, SHA256: hash("private native fixture, never executed")}, Daemon: supervisor.PeerArtifact{Path: data + "/bin/current/ottod", SHA256: files[0].SHA256}, SocketPath: data + "/desktop-ipc/host.sock", AllowWailsNativeOrigin: allowNativeOrigin}
	loaded := false
	s, e := supervisor.New(context.Background(), supervisor.Options{Home: filepath.Join(root, "home"), DataDir: data, LogDir: filepath.Join(root, "logs"), UID: uint32(os.Getuid()), Label: "com.otto.fixture.peer-entry", APIOrigin: "http://127.0.0.1:17700", AppVersion: "fixture", Artifacts: files, Peer: &peer, Publish: func(context.Context, bridge.DaemonReport) error { return nil }, Commands: supervisor.CommandRunnerFunc(func(_ context.Context, args ...string) (supervisor.CommandResult, error) {
		switch args[0] {
		case "print":
			return supervisor.CommandResult{Success: loaded}, nil
		case "bootout":
			loaded = false
		case "bootstrap":
			loaded = true
		}
		return supervisor.CommandResult{Success: true}, nil
	})})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close(context.Background())
	if _, e = s.DaemonInstall(context.Background()); e != nil {
		t.Fatal(e)
	}
	descriptor := data + "/bin/current/desktop-peer.json"
	exe, e := filepath.EvalSymlinks(peer.Daemon.Path)
	if e != nil {
		t.Fatal(e)
	}
	return descriptor, peer, exe
}
func TestDesktopPeerEntryAbsentPreservesBootOptions(t *testing.T) {
	base := daemon.BootOptions{MCPToolsBinary: "captured helper", Version: "kept"}
	queries := []string{}
	for _, present := range []bool{false, true} {
		got, e := desktopPeerBootOptions(context.Background(), func(key string) (string, bool) { queries = append(queries, key); return "", present }, "", uint32(os.Getuid()), base)
		if e != nil || !reflect.DeepEqual(got, base) {
			t.Fatal("empty selector changed development boot", e)
		}
	}
	for _, key := range queries {
		if key != supervisor.PeerDescriptorEnvironment {
			t.Fatal("unrelated environment read")
		}
	}
}
func TestDesktopPeerEntryRequiresCompleteDescriptorAndActualSelfAssociation(t *testing.T) {
	descriptor, peer, exe := daemonPeerFixture(t, true)
	lookup := func(key string) (string, bool) {
		if key != supervisor.PeerDescriptorEnvironment {
			t.Fatal("unrelated environment read")
		}
		return descriptor, true
	}
	base := daemon.BootOptions{MCPToolsBinary: exe, Version: "source"}
	got, e := desktopPeerBootOptions(context.Background(), lookup, exe, uint32(os.Getuid()), base)
	if e != nil || got.DesktopPeer == nil {
		t.Fatal("trusted peer not composed", e)
	}
	if !got.NativeTelemetry || !got.HostOptions.AllowWailsNativeOrigin || got.DesktopPeer.SocketPath != peer.SocketPath || got.DesktopPeer.TrustedExecutable != (desktopipc.Artifact{Path: peer.Desktop.Path, SHA256: peer.Desktop.SHA256}) || got.MCPToolsBinary != exe {
		t.Fatal("trusted selectors lost")
	}
	if base.NativeTelemetry || base.DesktopPeer != nil || base.HostOptions.AllowWailsNativeOrigin {
		t.Fatal("caller options mutated")
	}
	// The same content in an unrelated executable cannot become the installed daemon.
	raw, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	copy := filepath.Join(t.TempDir(), "ottod")
	if e = os.WriteFile(copy, raw, 0755); e != nil {
		t.Fatal(e)
	}
	for _, other := range []string{copy, peer.Desktop.Path, "relative/ottod"} {
		if _, e = desktopPeerBootOptions(context.Background(), lookup, other, uint32(os.Getuid()), base); e == nil {
			t.Fatal("foreign current executable accepted")
		}
	}
	// Raw OS aliases selecting the actual daemon are equivalent; no lexical cleanup.
	alias := filepath.Join(t.TempDir(), "selected")
	if e = os.Symlink(filepath.Dir(exe), alias); e != nil {
		t.Fatal(e)
	}
	if _, e = desktopPeerBootOptions(context.Background(), lookup, alias+"/ottod", uint32(os.Getuid()), base); e != nil {
		t.Fatal("actual alias rejected", e)
	}
	if _, e = desktopPeerBootOptions(context.Background(), lookup, exe, uint32(os.Getuid())+1, base); e == nil {
		t.Fatal("wrong descriptor owner accepted")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = desktopPeerBootOptions(canceled, lookup, exe, uint32(os.Getuid()), base); e == nil {
		t.Fatal("canceled preparation accepted")
	}
	if e = os.WriteFile(peer.Desktop.Path, []byte("changed native bytes"), 0755); e != nil {
		t.Fatal(e)
	}
	if _, e = desktopPeerBootOptions(context.Background(), lookup, exe, uint32(os.Getuid()), base); e == nil {
		t.Fatal("changed selected native bytes accepted")
	}
}

func TestDesktopPeerEntryDoesNotInventNativeOriginPermission(t *testing.T) {
	descriptor, _, exe := daemonPeerFixture(t, false)
	base := daemon.BootOptions{}
	base.HostOptions.AllowWailsNativeOrigin = true
	lookup := func(key string) (string, bool) {
		if key != supervisor.PeerDescriptorEnvironment {
			t.Fatal("unrelated environment read")
		}
		return descriptor, true
	}
	got, err := desktopPeerBootOptions(context.Background(), lookup, exe, uint32(os.Getuid()), base)
	if err != nil || !got.NativeTelemetry || got.DesktopPeer == nil || got.HostOptions.AllowWailsNativeOrigin {
		t.Fatal("descriptor CORS bool not preserved", err)
	}
	if err = os.Remove(descriptor); err != nil {
		t.Fatal(err)
	}
	rejected, err := desktopPeerBootOptions(context.Background(), lookup, exe, uint32(os.Getuid()), base)
	if err == nil || !reflect.DeepEqual(rejected, base) {
		t.Fatal("invalid descriptor altered boot options", err)
	}
}
