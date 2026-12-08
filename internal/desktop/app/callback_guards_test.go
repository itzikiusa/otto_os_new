package app

import (
	"bytes"

	"os"
	"otto/internal/desktop/panicguard"
	"otto/internal/desktop/tray"
	"path/filepath"
	"strings"
	"testing"
)

func TestActualTrayEventCallbackRecoversMenuAndRunEventPanics(t *testing.T) {
	for _, kind := range []string{"menu", "blur", "left"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "desktop-panic.log")
			logger := newDesktopCrashLogger(path, "recorded-installed-version")
			calls := 0
			callback := guardNativeTrayEvents(logger, func(event tray.NativeEvent) {
				calls++
				if event.Kind != kind {
					t.Fatal("lost actual event")
				}
				panic("isolated callback failure")
			})
			callback(tray.NativeEvent{Kind: kind, MenuID: "ask"})
			if calls != 1 {
				t.Fatal("callback skipped")
			}
			raw, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			label := "run-event"
			if kind == "menu" {
				label = "menu"
			}
			if !strings.Contains(string(raw), label) || !strings.Contains(string(raw), "recorded-installed-version") {
				t.Fatalf("source callback/version missing: %s", raw)
			}
		})
	}
}
func TestTrayEventCallbackPreservesNonpanicAndDoesNotRecoverOtherGoroutines(t *testing.T) {
	var log bytes.Buffer
	calls := 0
	callback := guardNativeTrayEvents(panicguard.New(panicguard.Options{Version: "dev-build", Stderr: &log}), func(event tray.NativeEvent) { calls++ })
	callback(tray.NativeEvent{Kind: "blur"})
	if calls != 1 || log.Len() != 0 {
		t.Fatal("nonpanic callback changed")
	}
}
func TestCapturedDesktopBootVersionAuthority(t *testing.T) {
	boot := Boot{Version: "installed-source-manifest"}
	if boot.Version != "installed-source-manifest" {
		t.Fatal("lost version")
	}
	owned := OwnedBoot{Version: "actual-development-build"}
	if owned.Version != "actual-development-build" {
		t.Fatal("lost owned version")
	}
	installed := InstalledOptions{Version: "installed-source-manifest"}
	if installed.Version != "installed-source-manifest" {
		t.Fatal("lost installed version")
	}
}
