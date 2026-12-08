package archive

import (
	"context"
	"testing"
)

func TestNativeNoticeFullArchiveKeepsOriginalTupleInert(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	seedSource(t, source)
	src, _ := engine(t, source)
	if _, e := source.Writer.Exec(`INSERT INTO session_native_notices(session_id,notice_id,thread_id,turn_id,kind,epoch,revision,state) VALUES('session','original-notice','actual-thread','actual-turn','turn_end',42,7,'pending')`); e != nil {
		t.Fatal(e)
	}
	full, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if len(full.Records["session_native_notices"]) != 1 {
		t.Fatal("full archive omitted original native notice")
	}
	var original string
	if e = source.Reader.QueryRow(`SELECT state FROM session_native_notices WHERE notice_id='original-notice'`).Scan(&original); e != nil || original != "pending" {
		t.Fatal("snapshot mutated source delivery state", original, e)
	}
	portable, e := src.BuildSnapshot(ctx, SnapshotOptions{Portable: true})
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := portable.Records["session_native_notices"]; ok {
		t.Fatal("portable configuration leaked conversation notice")
	}
	target := pool(t)
	dst, _ := engine(t, target)
	preview, e := dst.PreviewRestore(ctx, full, Abort)
	if e != nil || !preview.CanRestore {
		t.Fatal(preview, e)
	}
	if _, e = dst.RestoreSnapshot(ctx, full, RestoreOptions{Abort, preview.PreviewToken, true}); e != nil {
		t.Fatal(e)
	}
	var id, thread, turn, kind, state string
	var epoch, revision uint64
	e = target.Reader.QueryRow(`SELECT notice_id,thread_id,turn_id,kind,epoch,revision,state FROM session_native_notices WHERE session_id='session'`).Scan(&id, &thread, &turn, &kind, &epoch, &revision, &state)
	if e != nil || id != "original-notice" || thread != "actual-thread" || turn != "actual-turn" || kind != "turn_end" || epoch != 42 || revision != 7 || state != "historical" {
		t.Fatal("restore regenerated ordering or resurrected attention", id, thread, turn, kind, epoch, revision, state, e)
	}
}
