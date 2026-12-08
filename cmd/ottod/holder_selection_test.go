package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/desktop/ownedchild"
)

func TestFinishedHolderSelectionRetainsLegacyAndUsesCapturedRole(t *testing.T) {
	legacy := filepath.Join(t.TempDir(), "ottod")
	factory, err := capturedSessionHolders(context.Background(), legacy, ownedchild.Artifact{})
	if err != nil {
		t.Fatal(err)
	}
	config, err := factory("/private/otto-holder-selection")
	if err != nil || config == nil || config.Launcher.Program != legacy || len(config.Launcher.Args) != 1 || config.Launcher.Args[0] != "pty-holder" {
		t.Fatalf("legacy explicit holder binding: config=%#v err=%v", config, err)
	}
	helper := filepath.Join(t.TempDir(), "otto-pty-holder")
	if err := os.WriteFile(helper, []byte("private inert finished helper; never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	captured, err := ownedchild.CaptureArtifact(context.Background(), helper)
	if err != nil {
		t.Fatal(err)
	}
	resolvedHelper, err := filepath.EvalSymlinks(helper)
	if err != nil {
		t.Fatal(err)
	}
	factory, err = capturedSessionHolders(context.Background(), legacy, captured)
	if err != nil {
		t.Fatal(err)
	}
	config, err = factory("/private/otto-holder-selection")
	if err != nil || config == nil || config.Launcher.Program != resolvedHelper || len(config.Launcher.Args) != 1 || config.Launcher.Args[0] != "pty-holder" {
		t.Fatalf("finished helper binding: config=%#v err=%v", config, err)
	}
	if err := os.WriteFile(helper, []byte("changed selected artifact"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := capturedSessionHolders(context.Background(), legacy, captured); err == nil {
		t.Fatal("changed declared helper silently fell back to daemon")
	}
	if err := os.Remove(helper); err != nil {
		t.Fatal(err)
	}
	if _, err := capturedSessionHolders(context.Background(), legacy, captured); err == nil {
		t.Fatal("missing declared helper silently fell back to daemon")
	}
}

func TestFinishedHolderSelectionRejectsUnusableOrCanceledCapture(t *testing.T) {
	if _, err := capturedSessionHolders(nil, "/private/ottod", ownedchild.Artifact{}); err == nil {
		t.Fatal("nil lifetime accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := capturedSessionHolders(ctx, "/private/ottod", ownedchild.Artifact{}); err == nil {
		t.Fatal("canceled lifetime accepted")
	}
	helper := filepath.Join(t.TempDir(), "inert")
	if err := os.WriteFile(helper, []byte("private nonexecutable bytes"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, selected := range []ownedchild.Artifact{{Path: "relative", SHA256: "bad"}, {Path: helper, SHA256: "bad"}, {SHA256: "bad"}} {
		if _, err := capturedSessionHolders(context.Background(), "/private/ottod", selected); err == nil {
			t.Fatal("invalid declared helper fell back to daemon", selected.Path)
		}
	}
}

func TestFinishedHolderFactoryStaysOnCapturedGenerationAcrossCurrentSwitch(t *testing.T) {
	root := t.TempDir()
	oldDir := filepath.Join(root, "old")
	nextDir := filepath.Join(root, "next")
	for _, dir := range []string{oldDir, nextDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	original := filepath.Join(oldDir, "otto-pty-holder")
	replacement := filepath.Join(nextDir, "otto-pty-holder")
	if err := os.WriteFile(original, []byte("old captured inert helper"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replacement, []byte("next generation inert helper"), 0755); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(root, "current")
	if err := os.Symlink(oldDir, current); err != nil {
		t.Fatal(err)
	}
	selected, err := ownedchild.CaptureArtifact(context.Background(), filepath.Join(current, "otto-pty-holder"))
	if err != nil {
		t.Fatal(err)
	}
	factory, err := capturedSessionHolders(context.Background(), filepath.Join(root, "ottod"), selected)
	if err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(root, "pending")
	if err := os.Symlink(nextDir, pending); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pending, current); err != nil {
		t.Fatal(err)
	}
	assertOld := func() {
		t.Helper()
		cfg, err := factory("/private/otto-holder-selection")
		if err != nil || cfg == nil {
			t.Fatal("captured factory unavailable", err)
		}
		actual, err := os.Stat(cfg.Launcher.Program)
		if err != nil {
			t.Fatal(err)
		}
		expected, err := os.Stat(original)
		if err != nil || !os.SameFile(actual, expected) {
			t.Fatal("old serving daemon selected a changed current generation", err)
		}
	}
	assertOld()
	if err := os.Remove(replacement); err != nil {
		t.Fatal(err)
	}
	assertOld()
}
