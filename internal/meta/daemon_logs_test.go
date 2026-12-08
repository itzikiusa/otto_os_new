package meta

import (
	"context"
	"errors"
	"fmt"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func logDir(t *testing.T, files map[string]string) string {
	t.Helper()
	p := t.TempDir()
	for n, s := range files {
		if e := os.WriteFile(filepath.Join(p, n), []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	return p
}
func TestSourceFullAndTail(t *testing.T) {
	var lines []string
	for i := 0; i < 800; i++ {
		lines = append(lines, fmt.Sprint("line ", i))
	}
	p := logDir(t, map[string]string{"ottod.log.2026-06-13": strings.Join(lines, "\n")})
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{File: "ottod.log.2026-06-13", Mode: "all"})
	if e != nil || !strings.Contains(r.Content, "line 0") || !strings.Contains(r.Content, "line 799") {
		t.Fatal(r, e)
	}
	p = logDir(t, map[string]string{"ottod.log.2026-06-13": "a\nb\nc\nd\n"})
	n := uint64(2)
	r, e = ReadDaemonLogs(context.Background(), p, DaemonLogsParams{File: "ottod.log.2026-06-13", Mode: "tail", Lines: &n})
	if e != nil || r.Content != "c\nd\n" || r.Offset != 4 || r.NextOffset != 8 {
		t.Fatal(r, e)
	}
}
func TestSourceTraversalAndUpdates(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log.2026-06-13": "first\nsecond\n"})
	if _, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{File: "../secret"}); e == nil {
		t.Fatal("traversal")
	} else {
		var problem core.Error
		if !errors.As(e, &problem) || problem.Kind != core.Invalid {
			t.Fatal("source traversal error kind", e)
		}
	}
	n := uint64(6)
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{File: "ottod.log.2026-06-13", Mode: "since", Offset: &n})
	if e != nil || r.Content != "second\n" || r.Offset != 6 || r.NextOffset != 13 || r.Truncated {
		t.Fatal(r, e)
	}
}
func TestSourceCapWholeLines(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log": "aaaa\nbbbb\ncccc\n"})
	c, e := readLogsCapped(context.Background(), filepath.Join(p, "ottod.log"), 0, 7)
	if e != nil || !c.Truncated || c.Content != "cccc\n" || c.Offset != 10 || c.NextOffset != 15 {
		t.Fatal(c, e)
	}
	c, e = readLogsCapped(context.Background(), filepath.Join(p, "ottod.log"), 0, 100)
	if e != nil || c.Truncated || len(c.Content) != 15 {
		t.Fatal(c, e)
	}
}
func TestSourceAllFilesNewestOffset(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log.2026-06-12": "old\n", "ottod.log.2026-06-13": "new1\nnew2\n", "ignore.txt": "not a log"})
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{File: "__all__"})
	if e != nil || r.NextOffset != 10 || r.Offset != 0 || r.Truncated || r.Content != "===== ottod.log.2026-06-12 =====\nold\n\n===== ottod.log.2026-06-13 =====\nnew1\nnew2\n" || strings.Contains(r.Content, "not a log") {
		t.Fatal(r, e)
	}
}
func TestSourceDefaultSelectionAndUnknownMode(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log.a": "old", "ottod.log.b": "new"})
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{Mode: "unknown"})
	if e != nil || r.Selected != "ottod.log.b" || r.Mode != "all" || r.Content != "new" {
		t.Fatal(r, e)
	}
}
func TestPrivateBoundsAndCancellation(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log": strings.Repeat("x\n", int(MaxLogContentBytes))})
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{})
	if e != nil || !r.Truncated || len(r.Content) > int(MaxLogContentBytes) {
		t.Fatal(len(r.Content), e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = ReadDaemonLogs(ctx, p, DaemonLogsParams{}); e == nil {
		t.Fatal("canceled read")
	}
}

func TestSourceLogSelectionSkipsDirectoriesAndSymlinks(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log.a": "visible"})
	secret := filepath.Join(t.TempDir(), "private")
	if e := os.WriteFile(secret, []byte("do not expose"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(secret, filepath.Join(p, "ottod.log.b")); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(p, "ottod.log.c"), 0700); e != nil {
		t.Fatal(e)
	}
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{File: "__all__"})
	if e != nil || len(r.Files) != 1 || strings.Contains(r.Content, "do not expose") {
		t.Fatal(r, e)
	}
}
func TestSourceLogLossyGroupsRemainByteOffsetBased(t *testing.T) {
	p := logDir(t, map[string]string{"ottod.log": string([]byte{0xff, 0xff, '\n', 'x'})})
	r, e := ReadDaemonLogs(context.Background(), p, DaemonLogsParams{})
	if e != nil || r.Content != "\uFFFD\uFFFD\nx" || r.Offset != 0 || r.NextOffset != 4 {
		t.Fatal(r, e)
	}
}
