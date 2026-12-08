package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInformationalFlagsNeverBootProfile(t *testing.T) {
	for _, arg := range []string{"--help", "--version"} {
		t.Run(arg, func(t *testing.T) {
			var out, diagnostic bytes.Buffer
			if code := run(context.Background(), []string{arg}, &out, &diagnostic); code != 0 || out.Len() == 0 {
				t.Fatalf("code=%d out=%q diagnostic=%q", code, out.String(), diagnostic.String())
			}
		})
	}
}
func TestInvalidDesktopArgumentsFailBeforeProfileMutation(t *testing.T) {
	for _, args := range [][]string{{}, {"--data-dir", "PROFILE", "--port", "65536"}, {"--data-dir", "PROFILE", "extra"}, {"--data-dir", "PROFILE", "--unknown"}, {"--data-dir", "PROFILE", "--sql-worker", "relative-worker"}} {
		profile := filepath.Join(t.TempDir(), "uncreated")
		copied := append([]string(nil), args...)
		for i, arg := range copied {
			if arg == "PROFILE" {
				copied[i] = profile
			}
		}
		var out, diagnostic bytes.Buffer
		if code := run(context.Background(), copied, &out, &diagnostic); code != 2 {
			t.Fatalf("%v code=%d: %s", copied, code, diagnostic.String())
		}
		if _, err := os.Stat(profile); !os.IsNotExist(err) {
			t.Fatalf("invalid flags touched profile: %v", err)
		}
	}
}
func TestMissingBuiltAssetsNeverCreatesProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profile")
	var out, diagnostic bytes.Buffer
	code := run(context.Background(), []string{"--data-dir", profile, "--ui-dir", t.TempDir()}, &out, &diagnostic)
	if code != 1 || !strings.Contains(diagnostic.String(), "index.html") {
		t.Fatalf("code=%d diagnostic=%s", code, diagnostic.String())
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("missing assets touched profile: %v", err)
	}
}
