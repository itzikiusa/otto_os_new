package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/supervisor"
)

func TestHeadlessHolderArgPairPreservesLegacyCallerAndDisposableMode(t *testing.T) {
	for _, input := range [][]string{nil, {}, {"--version"}, {"pty-holder", "--version", "ignored"}, {"desktop-owned"}, {"e2e-disposable"}, {"unknown"}} {
		remaining, artifact, present, err := parseHeadlessHolderArgs(input)
		if err != nil || present || artifact != (ownedchild.Artifact{}) || !reflect.DeepEqual(remaining, input) {
			t.Fatalf("legacy argv changed: input=%q remaining=%q present=%v err=%v", input, remaining, present, err)
		}
	}
	path := "/private/finished/otto-pty-holder"
	hash := strings.Repeat("a", 64)
	for _, input := range [][]string{{"--pty-holder", path, "--pty-holder-sha256", hash}, {"e2e-disposable", "--pty-holder", path, "--pty-holder-sha256", hash}, {"--pty-holder-sha256=" + hash, "--pty-holder=" + path, "e2e-disposable"}} {
		original := append([]string(nil), input...)
		remaining, artifact, present, err := parseHeadlessHolderArgs(input)
		if err != nil || !present || artifact != (ownedchild.Artifact{Path: path, SHA256: hash}) || !reflect.DeepEqual(input, original) {
			t.Fatal("valid explicit pair changed", remaining, present, err)
		}
		args, retire := daemonLifetimeArgs(remaining)
		wantRetire := strings.Contains(strings.Join(input, " "), "e2e-disposable")
		if retire != wantRetire || len(args) != 0 {
			t.Fatal("explicit lifetime changed", args, retire, wantRetire)
		}
	}
}

func TestHeadlessHolderMalformedPairsNeverBecomeLegacy(t *testing.T) {
	path := "/private/finished/otto-pty-holder"
	hash := strings.Repeat("a", 64)
	cases := [][]string{{"--pty-holder"}, {"--pty-holder", path}, {"--pty-holder-sha256", hash}, {"--pty-holder=", "--pty-holder-sha256=" + hash}, {"--pty-holder=" + path, "--pty-holder-sha256="}, {"--pty-holder", "--pty-holder-sha256", hash}, {"--pty-holder", "relative", "--pty-holder-sha256", hash}, {"--pty-holder", path, "--pty-holder-sha256", strings.Repeat("A", 64)}, {"--pty-holder", path, "--pty-holder-sha256", strings.Repeat("z", 64)}, {"--pty-holder", path, "--pty-holder-sha256", hash[:63]}, {"--pty-holder", path, "--pty-holder", path, "--pty-holder-sha256", hash}, {"--pty-holder", path, "--pty-holder-sha256", hash, "--pty-holder-sha256", hash}, {"e2e-disposable", "extra", "--pty-holder", path, "--pty-holder-sha256", hash}}
	for _, args := range cases {
		if _, _, present, err := parseHeadlessHolderArgs(args); err == nil || !present {
			t.Fatalf("malformed pair downgraded: %q present%v err%v", args, present, err)
		}
	}
	for _, mode := range []string{"desktop-owned", "pty-holder", "mcp-tools", "mcp-server", "room-ocr", "apiclient-script", "--version", "unknown"} {
		args := []string{mode, "--pty-holder", path, "--pty-holder-sha256", hash}
		if _, _, _, err := parseHeadlessHolderArgs(args); err == nil {
			t.Fatal("mixed helper/desktop mode accepted", mode)
		}
	}
}

func TestHeadlessHolderFailuresAndAuthorityConflictsPrecedeProfileMutation(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "must-not-exist")
	t.Setenv("OTTO_DATA_DIR", profile)
	t.Setenv(supervisor.PeerDescriptorEnvironment, "")
	hash := strings.Repeat("a", 64)
	for _, args := range [][]string{{"--pty-holder", "/private/nonexistent-helper", "--pty-holder-sha256", hash}, {"--pty-holder", "relative", "--pty-holder-sha256", hash}, {"desktop-owned", "--pty-holder", "/private/nonexistent-helper", "--pty-holder-sha256", hash}} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code != 2 || out.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("invalid headless admission code%d out%q stderr%q", code, out.String(), stderr.String())
		}
		if _, err := os.Stat(profile); !os.IsNotExist(err) {
			t.Fatal("invalid selector touched profile", err)
		}
	}
	t.Setenv(supervisor.PeerDescriptorEnvironment, "/private/descriptor-must-not-be-read")
	var out, stderr bytes.Buffer
	args := []string{"--pty-holder", "/private/nonexistent-helper", "--pty-holder-sha256", hash}
	if code := run(context.Background(), args, &out, &stderr); code != 2 || !strings.Contains(stderr.String(), "conflicts with installed") {
		t.Fatal("installed selector conflict lost", code, stderr.String())
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatal("authority conflict touched profile", err)
	}
}

func TestHeadlessHolderActualHelperEntryRejectsMixedPairBeforeStdin(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "must-not-exist")
	marker := "1"
	args := []string{"pty-holder", "--pty-holder", "/private/nonexistent-helper", "--pty-holder-sha256", strings.Repeat("a", 64)}
	code, out, stderr := invokeOttodHelper(t, args, &marker, profile, "not JSON")
	if code != 2 || out != "" || !strings.Contains(stderr, "headless PTY holder") {
		t.Fatal("headless flags reached actual helper stdin", code, out, stderr)
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatal("mixed actual helper opened profile", err)
	}
}

func TestHeadlessHolderVerifiedCanonicalTargetRejectsChangedOrUnusableBytes(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "otto-pty-holder")
	if err := os.WriteFile(path, []byte("private finished inert helper; never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	selected, err := ownedchild.CaptureArtifact(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	factory, err := headlessSessionHolders(context.Background(), "/private/ottod", selected, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := factory("/private/headless-selector")
	if err != nil || cfg == nil || cfg.Launcher.Program != path || len(cfg.Launcher.Args) != 1 || cfg.Launcher.Args[0] != "pty-holder" {
		t.Fatal("verified explicit helper not selected", cfg, err)
	}
	alias := filepath.Join(root, "current-helper")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	aliased := selected
	aliased.Path = alias
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", aliased, ""); err == nil {
		t.Fatal("symlink selector accepted instead of canonical target")
	}
	dirty := selected
	dirty.Path = root + "/./otto-pty-holder"
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", dirty, ""); err == nil {
		t.Fatal("noncanonical selector accepted")
	}
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", selected, "/private/peer"); err == nil {
		t.Fatal("installed authority overridden")
	}
	if err := os.WriteFile(path, []byte("changed helper"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", selected, ""); err == nil {
		t.Fatal("changed helper downgraded to legacy")
	}
	selected, err = ownedchild.CaptureArtifact(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", selected, ""); err == nil {
		t.Fatal("nonexecutable helper accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", selected, ""); err == nil {
		t.Fatal("missing helper downgraded to legacy")
	}
	if _, err := headlessSessionHolders(nil, "/private/ottod", selected, ""); err == nil {
		t.Fatal("nil selector lifetime accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := headlessSessionHolders(ctx, "/private/ottod", selected, ""); err == nil {
		t.Fatal("canceled selector lifetime accepted")
	}
	if _, err := headlessSessionHolders(context.Background(), "/private/ottod", ownedchild.Artifact{}, ""); err == nil {
		t.Fatal("explicit empty artifact became omission")
	}
}
