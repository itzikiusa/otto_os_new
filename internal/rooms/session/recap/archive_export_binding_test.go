package recap

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSavedArchiveExportKeepsExtentAndRecoveryOnCapturedDescriptor(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "archives")
	author, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = author.Close(ctx) })
	meta := archiveMetadata("owner")
	meta.Status = Stopped
	a, err := author.Create(meta)
	if err != nil {
		t.Fatal(err)
	}
	path, err := a.EventsPath()
	if err != nil {
		t.Fatal(err)
	}
	const first = "{\"seq\":1,\"created_at\":\"2025-05-01T10:00:00Z\",\"capture_epoch\":2,\"payload\":{\"type\":\"terminal\",\"data_base64\":\"T0xE\"}}\n"
	const second = "{\"seq\":2,\"created_at\":\"2025-05-01T10:00:01Z\",\"capture_epoch\":2,\"payload\":{\"type\":\"terminal\",\"data_base64\":\"TkVX\"}}\n"
	if err := os.WriteFile(path, []byte(first+`{"seq":2`), 0600); err != nil {
		t.Fatal(err)
	}

	reader, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close(ctx) })
	unused := func(context.Context, JournalInput) (JournalCandidate, bool) {
		t.Fatal("a small archive should always use the original typed scan")
		return JournalCandidate{}, false
	}
	captured, n, gap, err := reader.OpenExport(ctx, meta.ID, "owner", unused)
	if err != nil {
		t.Fatal(err)
	}
	defer captured.Close()
	if n != uint64(len(first)) || !bytes.Contains(gap, []byte("archive_recovery")) {
		t.Fatalf("interrupted original was indexed incorrectly: %d %s", n, gap)
	}
	if err := os.Rename(path, path+".retained"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(first+second), 0600); err != nil {
		t.Fatal(err)
	}

	// Publish the complete replacement under the same ID. Its refreshed
	// index must not affect the already-open response's extent or suffix.
	current, replacedN, replacedGap, err := reader.OpenExport(ctx, meta.ID, "owner", unused)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	body, err := io.ReadAll(io.LimitReader(current, int64(replacedN)))
	if err != nil || string(body) != first+second || len(replacedGap) != 0 {
		t.Fatal("new export held a stale index, did not rewind, or kept the old recovery event", err)
	}
	body, err = io.ReadAll(io.LimitReader(captured, int64(n)))
	if err != nil || string(body) != first || !bytes.Contains(gap, []byte("archive_recovery")) {
		t.Fatal("old export lost the original journal or its recovery suffix", err)
	}
}
