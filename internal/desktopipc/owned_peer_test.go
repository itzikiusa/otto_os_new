//go:build darwin || linux

package desktopipc

import (
	"context"
	"errors"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
	"testing"
)

func TestOwnedClientExpectationCapturedWithoutPIDPayload(t *testing.T) {
	uid := uint32(501)
	path := "/private/tmp/ottod"
	original := processidentity.Basic{PID: 42, Birth: processidentity.Birth{Seconds: 77}, RealUID: &uid, Executable: &path}
	options := ClientOptions{ExpectedPeer: &original}
	got := copyExpectedPeer(options.ExpectedPeer)
	uid = 502
	path = "/foreign"
	original.PID = 99
	if got == nil || got.PID != 42 || *got.RealUID != 501 || *got.Executable != "/private/tmp/ottod" {
		t.Fatal("mutable identity selector retained", got)
	}
	if copyExpectedPeer(nil) != nil {
		t.Fatal("installed behavior gained invented expectedPID")
	}
	changed := *got
	changed.Birth.Seconds++
	if sameIdentity(*got, changed) {
		t.Fatal("reusedPID considered same original child")
	}
}

func TestConnectRegisteredRejectsForeignUIDAndMismatchedExecutableDigest(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "host.sock")
	exe := filepath.Join(dir, "ottod")
	if err := os.WriteFile(exe, []byte("inert-ottod-fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	wrongSHA := "0000000000000000000000000000000000000000000000000000000000000000"
	foreignUID := uint32(os.Getuid() + 1)

	// Missing/unowned socket with foreign UID and wrong digest must fail closed and never return a usable client.
	client, err := ConnectRegistered(context.Background(), ClientOptions{
		SocketPath:        sock,
		OwnerUID:          foreignUID,
		TrustedExecutable: Artifact{Path: exe, SHA256: wrongSHA},
	})
	if err == nil || client != nil {
		t.Fatalf("expected fail-closed error for foreign UID / wrong digest, got client=%v err=%v", client, err)
	}
	// Verify sameIdentity also rejects UID or executable drift fail-closed.
	ownerUID := uint32(os.Getuid())
	otherPath := filepath.Join(dir, "other-ottod")
	base := processidentity.Basic{PID: 100, Birth: processidentity.Birth{Seconds: 10}, RealUID: &ownerUID, Executable: &exe}
	uidDrift := processidentity.Basic{PID: 100, Birth: processidentity.Birth{Seconds: 10}, RealUID: &foreignUID, Executable: &exe}
	exeDrift := processidentity.Basic{PID: 100, Birth: processidentity.Birth{Seconds: 10}, RealUID: &ownerUID, Executable: &otherPath}
	if sameIdentity(base, uidDrift) {
		t.Fatal("foreign UID accepted as same peer identity")
	}
	if sameIdentity(base, exeDrift) {
		t.Fatal("mismatched executable path accepted as same peer identity")
	}
	if !errors.Is(ErrUnauthorized, ErrUnauthorized) {
		t.Fatal("ErrUnauthorized sentinel broken")
	}
}
