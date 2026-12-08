package sessionmanager

import (
	"context"
	"testing"
	"time"
)

func TestAgentRunDescendantCPUExcludesRootAndHandlesCycles(t *testing.T) {
	rows := []agentProcRow{{100, 1, 9000}, {200, 100, 200}, {300, 200, 310}, {400, 1, 999}}
	if got := descendantCPUMillis(100, rows); got != 510 {
		t.Fatal(got)
	}
	if got := descendantCPUMillis(400, rows); got != 0 {
		t.Fatal(got)
	}
	if got := descendantCPUMillis(1, []agentProcRow{{2, 1, 5}, {1, 2, 7}}); got != 12 {
		t.Fatal(got)
	}
	for _, c := range []struct {
		s    string
		want uint64
	}{{"1:02.34", 62340}, {"1:02:03.004", 3723004}, {"2-00:00:01", 172801000}} {
		got, ok := parseAgentCPUTime(c.s)
		if !ok || got != c.want {
			t.Fatal(c, got, ok)
		}
	}
	for _, s := range []string{"nope", "4", "1:x"} {
		if _, ok := parseAgentCPUTime(s); ok {
			t.Fatal(s)
		}
	}
	m, _, _, _ := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if m.TreeActive(ctx, "missing") {
		t.Fatal("unknown tree active")
	}
}

func TestAgentRunTreeActiveUsesActualPrivateDescendantCPU(t *testing.T) {
	m, _, _, ws := fixture(t)
	ready := func(id, marker string) {
		t.Helper()
		handle := m.LiveHandle(id)
		if handle == nil {
			t.Fatal("fixture lost its original PTY")
		}
		eventually(t, marker, func() bool {
			for _, line := range handle.ScreenRows() {
				if line == marker {
					return true
				}
			}
			return false
		})
	}

	root := shell(t, m, ws, "printf 'root ready\n'; while :; do :; done")
	ready(root.ID, "root ready")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if m.TreeActive(ctx, root.ID) {
		t.Fatal("root TUI CPU counted as descendant work")
	}
	if err := m.Remove(ctx, root.ID); err != nil {
		t.Fatal(err)
	}

	child := shell(t, m, ws, "/bin/sh -c 'echo descendant-ready; while :; do :; done' & worker=$!; wait \"$worker\"")
	ready(child.ID, "descendant-ready")
	if !m.TreeActive(ctx, child.ID) {
		t.Fatal("actual busy descendant was not progress")
	}
}
