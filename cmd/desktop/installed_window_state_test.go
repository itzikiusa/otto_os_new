package main

import (
	"context"
	"strings"
	"testing"
)

func TestInstalledLaunchCapturesWindowStateDataDirWithoutUserProfileBinding(t *testing.T) {
	f := launchFixture(t)
	plan, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.WindowStateDataDir != f.input.Config.DataDir {
		t.Fatalf("WindowStateDataDir = %q, want captured %q", plan.WindowStateDataDir, f.input.Config.DataDir)
	}
	if plan.StateDir != f.input.Config.DataDir+"/desktop" {
		t.Fatalf("StateDir = %q, want %q", plan.StateDir, f.input.Config.DataDir+"/desktop")
	}
	// Never falls back to an ambient legacy Tauri user profile path.
	if strings.HasSuffix(plan.WindowStateDataDir, "/Application Support/Otto") {
		t.Fatalf("installed launch bound unexpectedly to ambient legacy Otto profile: %q", plan.WindowStateDataDir)
	}
}

func TestTwoInstalledProfileCopiesIsolateWindowStateDirs(t *testing.T) {
	fA := launchFixture(t)
	fB := launchFixture(t)

	planA, err := prepareInstalledLaunch(context.Background(), fA.input)
	if err != nil {
		t.Fatalf("profile A prepare: %v", err)
	}
	planB, err := prepareInstalledLaunch(context.Background(), fB.input)
	if err != nil {
		t.Fatalf("profile B prepare: %v", err)
	}
	if planA.StateDir == planB.StateDir || planA.WindowStateDataDir == planB.WindowStateDataDir {
		t.Fatalf("two profile copies shared window state: A=(%q,%q) B=(%q,%q)",
			planA.StateDir, planA.WindowStateDataDir, planB.StateDir, planB.WindowStateDataDir)
	}
	if planA.HostOptions.Peer.SocketPath == planB.HostOptions.Peer.SocketPath {
		t.Fatalf("two profile copies shared IPC socket path: %q", planA.HostOptions.Peer.SocketPath)
	}
}
