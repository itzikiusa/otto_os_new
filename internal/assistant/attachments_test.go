package assistant

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"otto/internal/assistantrepo"
	"otto/internal/core"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAttachmentSourceNamesAndStrictBase64(t *testing.T) {
	for _, test := range []struct{ raw, want string }{{"report.pdf", "report.pdf"}, {"/tmp/x/../report.pdf", "report.pdf"}, {`C:\Users\me\scan.png`, "scan.png"}, {"..", ""}, {".env", ""}, {"a\x00b", ""}} {
		name := SafeAttachmentName(test.raw)
		if test.want == "" && name != nil || test.want != "" && (name == nil || *name != test.want) {
			t.Fatal(test.raw, name)
		}
	}
	name := SafeAttachmentName(strings.Repeat("é", 100))
	if name == nil || len(*name) != 150 {
		t.Fatal(name)
	}
	threads, repo, _, owner, _ := threadsFixture(t)
	files, _ := NewAttachments(threads)
	ctx := context.Background()
	thread, e := repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	for _, encoded := range []string{"YQ==\nYg==", "YR==", "YQ"} {
		_, e = files.Upload(ctx, owner, thread.ID, AttachmentReq{Name: "x.txt", ContentBase64: encoded})
		var d core.Error
		if !errors.As(e, &d) || d.Kind != core.Invalid || d.Detail != "content_base64 is not valid base64" {
			t.Fatal(encoded, e)
		}
	}
	_, e = files.Upload(ctx, "other", thread.ID, AttachmentReq{Name: "..", ContentBase64: "bad"})
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.NotFound {
		t.Fatal("owner before payload validation", e)
	}
}
func TestAttachmentActualPrivateWriteAndConfinedCleanup(t *testing.T) {
	threads, repo, _, owner, _ := threadsFixture(t)
	files, _ := NewAttachments(threads)
	ctx := context.Background()
	thread, e := repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	mime := " text/plain "
	input := AttachmentReq{Name: " notes.txt ", MIME: &mime, ContentBase64: " \n" + base64.StdEncoding.EncodeToString([]byte("private fixture")) + "\t"}
	a, e := files.Upload(ctx, owner, thread.ID, input)
	if e != nil || a.Name != "notes.txt" || a.MIME != mime || a.Size != 15 {
		t.Fatal(a, e)
	}
	b, e := files.Upload(ctx, owner, thread.ID, input)
	if e != nil || a.Path == b.Path {
		t.Fatal(b, e)
	}
	raw, e := os.ReadFile(a.Path)
	if e != nil || string(raw) != "private fixture" {
		t.Fatal(string(raw), e)
	}
	outside := filepath.Join(t.TempDir(), "keep.txt")
	if e = os.WriteFile(outside, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	_, paths, e := repo.DeleteThread(ctx, owner, thread.ID)
	if e != nil {
		t.Fatal(e)
	}
	files.RemoveFiles(owner, append(paths, outside, transcript.JoinPath(files.Inbox(owner), "..", "other")))
	if _, e = os.Stat(a.Path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("inbox attachment retained", e)
	}
	if _, e = os.Stat(outside); e != nil {
		t.Fatal("escaped cleanup", e)
	}
}
func TestAttachmentOrphanSweepSourceGraceReferenceAndLinks(t *testing.T) {
	inbox := t.TempDir()
	kept := filepath.Join(inbox, "kept.txt")
	old := filepath.Join(inbox, "orphan.txt")
	fresh := filepath.Join(inbox, "fresh.txt")
	for _, p := range []string{kept, old, fresh} {
		if e := os.WriteFile(p, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{kept, old} {
		if e := os.Chtimes(p, past, past); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(old, filepath.Join(inbox, "link")); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(inbox, "nested"), 0700); e != nil {
		t.Fatal(e)
	}
	got := OrphanInboxFiles(inbox, []string{kept}, 24*time.Hour)
	if len(got) != 1 || got[0] != old {
		t.Fatal(got)
	}
}
