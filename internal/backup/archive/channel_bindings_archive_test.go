package archive

import (
	"context"
	"testing"
)

func TestChannelBindingsFullArchiveRetainsDeletionAuthorityPortableOmitsIt(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	src, _ := engine(t, source)
	empty, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if rows, ok := empty.Records["channel_conversation_bindings"]; !ok || len(rows) != 0 {
		t.Fatal("full archive omitted empty authority table", ok, len(rows))
	}
	if _, e = source.Writer.Exec("INSERT INTO channel_conversation_bindings(workspace_id,channel,chat,has_thread,thread,session_id,detached,needs_history,updated_at) VALUES('w','slack','C',1,'10.000001','physically-deleted',1,0,'now')"); e != nil {
		t.Fatal(e)
	}
	full, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if rows := full.Records["channel_conversation_bindings"]; len(rows) != 1 || rows[0]["session_id"] != "physically-deleted" {
		t.Fatal("full archive lost tombstone", rows)
	}
	portable, e := src.BuildSnapshot(ctx, SnapshotOptions{Portable: true})
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := portable.Records["sessions"]; ok {
		t.Fatal("portable archive contains sessions")
	}
	if _, ok := portable.Records["channel_conversation_bindings"]; ok {
		t.Fatal("portable archive contains nonportable session authority")
	}
	target := pool(t)
	dst, _ := engine(t, target)
	preview, e := dst.PreviewRestore(ctx, full, Abort)
	if e != nil || !preview.CanRestore {
		t.Fatal("authority archive not restorable into empty schema", preview, e)
	}
	if _, e = dst.RestoreSnapshot(ctx, full, RestoreOptions{Abort, preview.PreviewToken, true}); e != nil {
		t.Fatal(e)
	}
	var id string
	var detached bool
	if e = target.Reader.QueryRow("SELECT session_id,detached FROM channel_conversation_bindings WHERE workspace_id='w' AND channel='slack' AND chat='C' AND has_thread=1 AND thread='10.000001'").Scan(&id, &detached); e != nil || id != "physically-deleted" || !detached {
		t.Fatal("restored authority lost key/tombstone", id, detached, e)
	}
}
