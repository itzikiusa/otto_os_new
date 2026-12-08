//go:build (darwin || linux) && cgo

package sessionmanager

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"otto/internal/pty"
)

func TestManagerHolderSocketFixtureUsesInheritedShortDirectory(t *testing.T) {
	calls := 0
	dir, err := managerHolderSocketDirectory(func(parent, pattern string) (string, error) {
		calls++
		if parent != "" || pattern != "osm-" {
			t.Fatal(parent, pattern)
		}
		return "/short/osm-owned", nil
	}, func(string) error { t.Fatal("short directory removed"); return nil })
	if err != nil || dir != "/short/osm-owned" || calls != 1 {
		t.Fatal(dir, err, calls)
	}
}
func TestManagerHolderSocketFixtureFallsBackOnlyWhenSocketBudgetExceeded(t *testing.T) {
	for _, n := range []int{78, 79, 110} {
		preferred := "/" + strings.Repeat("x", n-1)
		calls := 0
		var removed []string
		dir, err := managerHolderSocketDirectory(func(parent, pattern string) (string, error) {
			calls++
			if pattern != "osm-" {
				t.Fatal(pattern)
			}
			if calls == 1 {
				if parent != "" {
					t.Fatal(parent)
				}
				return preferred, nil
			}
			if parent != "/tmp" {
				t.Fatal("fallback must be explicitly short", parent)
			}
			return "/tmp/osm-owned", nil
		}, func(path string) error { removed = append(removed, path); return nil })
		if err != nil {
			t.Fatal(err)
		}
		if n+22 <= 100 {
			if dir != preferred || calls != 1 || len(removed) != 0 {
				t.Fatal(dir, calls, removed)
			}
		} else {
			if dir != "/tmp/osm-owned" || calls != 2 || len(removed) != 1 || removed[0] != preferred {
				t.Fatal(dir, calls, removed)
			}
		}
	}
}
func TestManagerHolderSocketFixtureDoesNotIgnoreFilesystemFailures(t *testing.T) {
	failure := errors.New("fixture filesystem unavailable")
	calls := 0
	if _, err := managerHolderSocketDirectory(func(string, string) (string, error) { return "", failure }, func(string) error { t.Fatal("remove after failed creation"); return nil }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := managerHolderSocketDirectory(func(string, string) (string, error) { calls++; return "/" + strings.Repeat("x", 100), nil }, func(string) error { return failure }); !errors.Is(err, failure) || calls != 1 {
		t.Fatal(err, calls)
	}
	calls = 0
	removed := 0
	if _, err := managerHolderSocketDirectory(func(string, string) (string, error) { calls++; return "/" + strings.Repeat("x", 100), nil }, func(string) error { removed++; return nil }); err == nil || calls != 2 || removed != 2 {
		t.Fatal(err, calls, removed)
	}
}
func TestManagerHolderSocketFixtureRealFilesystemPrivateNonceAndIsolation(t *testing.T) {
	root := t.TempDir()
	long := filepath.Join(root, strings.Repeat("x", 90))
	if err := os.Mkdir(long, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "keep-other-fixture-data")
	if err := os.WriteFile(marker, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	mkdir := func(parent, pattern string) (string, error) {
		if parent == "" {
			parent = long
		}
		return os.MkdirTemp(parent, pattern)
	}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		dir, err := managerHolderSocketDirectory(mkdir, os.Remove)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		if filepath.Dir(dir) != "/tmp" || seen[dir] {
			t.Fatal("not unique short fixture", dir)
		}
		seen[dir] = true
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Fatal(info, err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != os.Geteuid() {
			t.Fatal("holder fixture not owned")
		}
		socket := pty.NewHolderConfig(dir, pty.HolderLauncher{}).NewSocketPath()
		if len(socket) > 100 {
			t.Fatal("actual socket name exceeds source budget", socket)
		}
		entries, err := os.ReadDir(long)
		if err != nil || len(entries) != 0 {
			t.Fatal("discarded long nonce directory leaked", entries, err)
		}
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "preserve" {
		t.Fatal("other isolated fixture data changed", err)
	}
}
