//go:build (darwin || linux) && cgo

package pty

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const holderHelperPattern = "^TestHolderProcessHelper$"

func TestHolderProcessHelper(t *testing.T) {
	// Explicit test selection AND the internal marker are required, so running
	// the normal test suite can never accidentally enter a holder process.
	if flag.Lookup("test.run").Value.String() != holderHelperPattern || os.Getenv(HolderEnv) != "1" {
		return
	}
	os.Exit(RunHolderFromStdin())
}
func holderFixture(t *testing.T, script string) (*Handle, HolderConfig) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "op-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	config := NewHolderConfig(dir, HolderLauncher{Program: exe, Args: []string{"-test.run=" + holderHelperPattern}})
	config.OrphanTTL = time.Hour
	config.ExitLinger = time.Minute
	cwd := t.TempDir()
	h, err := SpawnHeld(config, CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &cwd}, 80, 24, json.RawMessage(`{"session_id":"disposable-session"}`))
	if err != nil {
		t.Fatal(err)
	}
	socket := h.HolderSocket()
	t.Cleanup(func() { _ = TerminateHolder(socket); _ = waitHolderGone(socket, 6*time.Second); h.Close() })
	return h, config
}

func TestHeldPTYDetachAdoptPreservesRealChildAndHistory(t *testing.T) {
	h, config := holderFixture(t, `stty -echo; i=1; while [ $i -le 40 ]; do printf 'LINE_%04d\n' "$i"; i=$((i+1)); done; printf 'READY\n'; while IFS= read -r line; do printf 'GOT:%s\n' "$line"; done`)
	waitTail(t, h, "READY")
	pid, seq, socket := h.PID(), h.SpawnSeq(), h.HolderSocket()
	if info := h.Holder(); info == nil || info.HolderPID == 0 || info.ChildPID == nil || int(*info.ChildPID) != pid || string(info.Meta) != `{"session_id":"disposable-session"}` {
		t.Fatalf("%+v", info)
	}
	if files := config.Sockets(); len(files) != 1 || files[0] != socket {
		t.Fatal(files)
	}
	if info, err := os.Stat(config.Dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal(info, err)
	}
	if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	h.Detach()
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	adopted, err := Adopt(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer adopted.Close()
	if adopted.PID() != pid || adopted.SpawnSeq() == seq || adopted.HasExited() {
		t.Fatal("adoption replaced live child")
	}
	if !strings.Contains(string(adopted.SnapshotWithHistory(4000)), "LINE_0001") {
		t.Fatal("adoption lost coherent history")
	}
	if err := adopted.Write([]byte("after-adopt\n")); err != nil {
		t.Fatal(err)
	}
	waitTail(t, adopted, "GOT:after-adopt")
	if err := adopted.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if cols, rows := adopted.Size(); cols != 120 || rows != 40 {
		t.Fatal(cols, rows)
	}
	adopted.SetHistoryCap(1000)
	if err := adopted.Kill(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if _, err := adopted.Wait(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestHolderSupersededClientNeverKillsNewOwner(t *testing.T) {
	first, _ := holderFixture(t, `stty -echo; printf 'READY\n'; while IFS= read -r line; do printf 'GOT:%s\n' "$line"; done`)
	waitTail(t, first, "READY")
	second, err := Adopt(first.HolderSocket())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	deadline := time.Now().Add(time.Second)
	for !first.state.held.detached.Load() {
		if time.Now().After(deadline) {
			t.Fatal("superseded reader did not detach")
		}
		time.Sleep(time.Millisecond)
	}
	if first.HasExited() {
		t.Fatal("supersession falsely reported child exit")
	}
	first.Close()
	if err := second.Write([]byte("new-owner\n")); err != nil {
		t.Fatal(err)
	}
	waitTail(t, second, "GOT:new-owner")
}

func TestHolderExitedWhileDetachedIsVisibleDuringAdopt(t *testing.T) {
	first, _ := holderFixture(t, `stty -echo; printf 'READY\n'; IFS= read -r line; printf 'FINAL\n'; exit 11`)
	waitTail(t, first, "READY")
	first.Detach()
	if err := first.Write([]byte("finish\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if code, err := first.Wait(ctx); err != nil || code != 11 {
		t.Fatal(code, err)
	}
	socket := first.HolderSocket()
	first.Close()
	second, err := Adopt(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if !second.HasExited() {
		t.Fatal("dead-on-arrival holder exit delayed until reader scheduling")
	}
	if code, err := second.Wait(ctx); err != nil || code != 11 {
		t.Fatal(code, err)
	}
	if !strings.Contains(string(second.ScreenSnapshot()), "FINAL") {
		t.Fatal("final output missing before exit")
	}
}

func TestHolderFrozenControlWorksWithDifferentClientMajor(t *testing.T) {
	h, _ := holderFixture(t, `trap '' HUP; trap 'exit 15' TERM; printf 'READY\n'; while :; do IFS= read -r line; done`)
	waitTail(t, h, "READY")
	socket := h.HolderSocket()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(7 * time.Second))
	if err := writeFrame(conn, frameHello, []byte(`{"proto_major":999}`)); err != nil {
		t.Fatal(err)
	}
	kind, _, err := readFrame(conn)
	if err != nil || kind != frameHelloAck {
		t.Fatal(kind, err)
	}
	if err := writeFrame(conn, frameKill, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(conn, frameRelease, nil); err != nil {
		t.Fatal(err)
	}
	if err := waitHolderGone(socket, 6*time.Second); err != nil {
		t.Fatal("frozen KILL/RELEASE ignored", err)
	}
}

func TestHolderStaleSocketAndShortPrivateConfig(t *testing.T) {
	dir, err := os.MkdirTemp("", "op-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "stale.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	listener.Close()
	_, err = Adopt(path)
	var typed *AdoptError
	if !errors.As(err, &typed) || typed.Kind != AdoptStale {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("stale socket not removed", err)
	}
	launcher := HolderLauncher{Program: "/bin/false"}
	short := HolderConfigForDataDir("/tmp/otto", launcher)
	if short == nil || short.Dir != "/tmp/otto/pty-holders" {
		t.Fatal(short)
	}
	long := HolderConfigForDataDir("/tmp/"+strings.Repeat("x", 120), launcher)
	if long != nil && len(long.NewSocketPath()) > 100 {
		t.Fatal("fallback socket path exceeds source bound")
	}
	if short.NewSocketPath() == short.NewSocketPath() {
		t.Fatal("socket names not unique")
	}
}

func TestHeldKillWhileWriterMissingConfirmsFreshConnectionTermination(t *testing.T) {
	h, _ := holderFixture(t, `trap '' HUP; trap 'exit 15' TERM; printf 'READY\n'; while :; do IFS= read -r line; done`)
	waitTail(t, h, "READY")
	h.state.held.dropWriter()
	started := time.Now()
	if err := h.Kill(); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("fallback terminate blocked caller")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := h.Wait(ctx); err != nil {
		t.Fatal("kill during reconnect was lost", err)
	}
	if err := waitHolderGone(h.HolderSocket(), 6*time.Second); err != nil {
		t.Fatal("exit reported before holder was gone", err)
	}
}

func TestHeldHistoryCapReachesAuthoritativeHolderBeforeReadoption(t *testing.T) {
	h, _ := holderFixture(t, `stty -echo; i=1; while [ $i -le 80 ]; do printf 'LINE_%04d\n' "$i"; i=$((i+1)); done; printf 'READY\n'; while IFS= read -r line; do printf 'GOT:%s\n' "$line"; done`)
	waitTail(t, h, "READY")
	h.SetHistoryCap(3)
	// The following INPUT_ACK orders after HISTORY_CAP on the same connection.
	if err := h.Write([]byte("after-cap\n")); err != nil {
		t.Fatal(err)
	}
	waitTail(t, h, "GOT:after-cap")
	socket := h.HolderSocket()
	h.Detach()
	h.Close()
	adopted, err := Adopt(socket)
	if err != nil {
		t.Fatal(err)
	}
	defer adopted.Close()
	replay := string(adopted.SnapshotWithHistory(4000))
	if strings.Contains(replay, "LINE_0001") {
		t.Fatal("daemon mirror shrank but authoritative holder retained old history")
	}
	if !strings.Contains(replay, "GOT:after-cap") {
		t.Fatal("holder cap update lost newest screen output")
	}
}
