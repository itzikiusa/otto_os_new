package mcphttp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type capabilityReviewDirectory struct {
	entry  os.DirEntry
	reads  int
	closed bool
	cancel context.CancelFunc
}

func (d *capabilityReviewDirectory) ReadDir(n int) ([]os.DirEntry, error) {
	d.reads++
	if d.cancel != nil {
		d.cancel()
	}
	if n < 0 {
		out := make([]os.DirEntry, 1000)
		for i := range out {
			out[i] = d.entry
		}
		return out, nil
	}
	if d.reads > 10 {
		return nil, io.EOF
	}
	return []os.DirEntry{d.entry}, nil
}
func (d *capabilityReviewDirectory) Close() error { d.closed = true; return nil }
func TestMCPCapabilityDirectoryBudgetStreamsEntries(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if e := os.Mkdir(filepath.Join(root, ".hidden"), 0700); e != nil {
		t.Fatal(e)
	}
	entries, e := os.ReadDir(root)
	if e != nil {
		t.Fatal(e)
	}
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		d := &capabilityReviewDirectory{entry: entries[0]}
		if cancelled {
			d.cancel = cancel
		}
		out := searchTreeWithOpen(ctx, root, root, "needle", searchLimits{max: 100, maxWalk: 2, maxBytes: 1024, deadline: time.Now().Add(time.Second)}, func(string) (capabilityDirectory, error) { return d, nil })
		cancel()
		want := "walk_limit"
		reads := 2
		if cancelled {
			want = "cancelled"
			reads = 1
		}
		if out.stopped == nil || *out.stopped != want || d.reads != reads || !d.closed {
			t.Fatalf("cancel=%v reads=%d want=%d closed=%v outcome=%+v", cancelled, d.reads, reads, d.closed, out)
		}
	}
}

func TestMCPCapabilityDirectoryEOFPreservesSourceStoppedNull(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "one.txt"), []byte("Alpha\n"), 0600); e != nil {
		t.Fatal(e)
	}
	out := searchTree(context.Background(), root, root, "alpha", searchLimits{max: 100, maxWalk: 20000, maxBytes: 1, deadline: time.Now().Add(time.Minute)})
	if len(out.matches) != 1 || out.stopped != nil {
		t.Fatalf("source exhausted iterator has stopped:null, not a budget stop after EOF: %+v", out)
	}
}

func TestMCPCapabilityFileSearchRootFinishesWithoutBudgetStop(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, "one.txt")
	if e := os.WriteFile(file, []byte("Alpha\n"), 0600); e != nil {
		t.Fatal(e)
	}
	out := searchTree(context.Background(), root, file, "alpha", searchLimits{max: 100, maxWalk: 20000, maxBytes: 1024, deadline: time.Now().Add(20 * time.Millisecond)})
	if len(out.matches) != 0 || out.stopped != nil {
		t.Fatalf("source read_dir(file) error ends the exhausted iterator without budget stop: %+v", out)
	}
}
