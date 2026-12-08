package sessionnested

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestProcessSnapshotRunsOnlyPrivateFixtureAndPreservesLossyUTF8(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if e := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\nprintf '100 1 00:01 \\377\\376\\342\\202\\n'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	rows := ProcessTable(context.Background())
	if len(rows) != 1 || rows[0].Args != "\ufffd\ufffd\ufffd" {
		t.Fatalf("source lossy grouping: %+v", rows)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if len(ProcessTable(ctx)) != 0 {
		t.Fatal("cancelled snapshot")
	}
}
