package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelperModesAndUnknownArgumentsNeverBootDaemon(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "must-not-exist")
	t.Setenv("OTTO_DATA_DIR", profile)
	for _, arg := range []string{"pty-holder", "room-ocr", "apiclient-script", "mcp-tools", "mcp-server", "unknown", "--unknown"} {
		t.Run(arg, func(t *testing.T) {
			var out, stderr bytes.Buffer
			var code int
			if arg == "pty-holder" || arg == "room-ocr" {
				var actualOut, actualErr string
				code, actualOut, actualErr = invokeOttodHelper(t, []string{arg}, nil, profile, "")
				out.WriteString(actualOut)
				stderr.WriteString(actualErr)
			} else {
				code = run(context.Background(), []string{arg}, &out, &stderr)
			}
			if code == 0 {
				t.Fatal("unimplemented mode returned success")
			}
			if arg == "room-ocr" {
				// Source OCR fails silently on invalid JPEG input, before any
				// native recognition or daemon/profile activation.
				if code != 1 || out.Len() != 0 || stderr.Len() != 0 {
					t.Fatalf("OCR invalid-input contract: code%d out%q stderr%q", code, out.String(), stderr.String())
				}
			} else if !strings.Contains(stderr.String(), arg) {
				t.Fatalf("missing explicit failure: %q", stderr.String())
			}
			if _, err := os.Stat(profile); !os.IsNotExist(err) {
				t.Fatalf("helper opened profile: %v", err)
			}
		})
	}
}

func TestVersionDoesNotBoot(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "must-not-exist")
	t.Setenv("OTTO_DATA_DIR", profile)
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, &out, &stderr); code != 0 {
		t.Fatalf("version failed: %d %s", code, stderr.String())
	}
	if !strings.Contains(out.String(), "ottod") || !strings.Contains(out.String(), "development") {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("version opened profile: %v", err)
	}
}
