//go:build darwin || linux

package codexapp

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func assertPeerReaped(t *testing.T, o Options) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(o.Dir, "pid"))
	if err != nil {
		t.Fatalf("peer never recorded owned process identity: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		t.Fatalf("invalid peer pid: %q %v", b, err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("Done/Open cancellation returned before owned child was reaped: pid=%d err=%v", pid, err)
	}
}

func awaitPeerPID(t *testing.T, o Options) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		b, err := os.ReadFile(filepath.Join(o.Dir, "pid"))
		if err == nil {
			if pid, e := strconv.Atoi(strings.TrimSpace(string(b))); e == nil && pid > 1 {
				return
			}
		}
		select {
		case <-deadline.C:
			t.Fatal("owned test peer never started")
		case <-tick.C:
		}
	}
}

func TestClientUsesAnOwnedProcessGroup(t *testing.T) {
	c, o := openTestClient(t, "")
	awaitPeerPID(t, o)
	b, err := os.ReadFile(filepath.Join(o.Dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		t.Fatal(err)
	}
	if pgid != pid {
		t.Fatalf("native peer inherited caller process group: pid=%d pgid=%d", pid, pgid)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	awaitDone(t, c)
	assertPeerReaped(t, o)
}
