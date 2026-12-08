package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"otto/internal/desktopipc"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestApplicationInstalledPeerConstructorInertThenOwnedActivation(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(exe)
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(raw)
	root, e := os.MkdirTemp("/tmp", "otto-app-peer-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	socket := filepath.Join(root, "peer.sock")
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.NativeTelemetry = true
		o.DesktopPeer = &DesktopPeerOptions{SocketPath: socket, TrustedExecutable: desktopipc.Artifact{Path: exe, SHA256: hex.EncodeToString(sum[:])}}
	})
	if _, e = os.Lstat(socket); !os.IsNotExist(e) {
		t.Fatal("constructor bound installed peer endpoint", e)
	}
	if e = f.app.startBackground(context.Background()); e != nil {
		t.Fatal(e)
	}
	info, e := os.Lstat(socket)
	if e != nil {
		t.Fatal("activation omitted installed peer endpoint", e)
	}
	if info.Mode()&os.ModeSocket == 0 {
		t.Fatal("installed peer endpoint is not actual Unix socket", info.Mode())
	}
	f.app.Close()
	if _, e = os.Lstat(socket); !os.IsNotExist(e) {
		t.Fatal("close did not remove owned installed endpoint", e)
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("peer close consumed borrowed Store", e)
	}
}
