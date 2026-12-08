package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledLaunchCapturesOptionalFinishedPTYHolder(t *testing.T) {
	f := launchFixture(t)
	body := []byte("private inert holder; never executed")
	path := filepath.Join(filepath.Dir(f.input.Executable), "otto-pty-holder")
	if err := os.WriteFile(path, body, 0755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	f.manifest.Files = append(f.manifest.Files, installedFileRecord{Path: "otto-pty-holder", SHA256: hex.EncodeToString(sum[:]), Mode: 0755})
	var err error
	f.input.Manifest, err = json.Marshal(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	peer := plan.HostOptions.Peer
	if peer == nil || peer.PTYHolder.Path != installedRawJoin(f.input.Config.DataDir, "bin/current/otto-pty-holder") || peer.PTYHolder.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("captured helper not bound to selected deployment: %#v", peer)
	}
	if err := os.WriteFile(path, []byte("changed selected helper"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareInstalledLaunch(context.Background(), f.input); err == nil {
		t.Fatal("installed holder hash mismatch accepted")
	}
}
