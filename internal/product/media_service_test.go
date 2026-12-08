package product

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/productrepo"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaActualUploadImmutableCASAndEvent(t *testing.T) {
	o, _ := runtimeFixture(t)
	repo := o.Repository
	ctx := context.Background()
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Media", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(32)
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	dir := t.TempDir()
	media, e := NewMediaService(MediaOptions{Store: o.Store, Repository: repo, Events: bus, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	att, e := media.Upload(ctx, story.ID, "owner", AttachmentUpload{Filename: `../private/file.html`, Mime: "text/html", DataB64: base64.StdEncoding.EncodeToString([]byte("<p>original</p>"))})
	if e != nil {
		t.Fatal(e)
	}
	if att.Filename != "file.html" || att.Kind != "file" || att.Mime != "text/html" || att.SHA256 != nil || att.Source != "user" {
		t.Fatal(att)
	}
	original := filepath.Join(dir, att.StoragePath)
	if b, e := media.Read(ctx, att); e != nil || string(b) != "<p>original</p>" {
		t.Fatal(string(b), e)
	}
	base := att.UpdatedAt.RFC3339()
	updated, e := media.PutContent(ctx, att, &base, base64.StdEncoding.EncodeToString([]byte("<p>edited</p>")))
	if e != nil {
		t.Fatal(e)
	}
	if updated.StoragePath == att.StoragePath || updated.SHA256 == nil || updated.Filename != att.Filename || updated.Mime != att.Mime || updated.SizeBytes != 13 || !updated.UpdatedAt.After(att.UpdatedAt) {
		t.Fatal(updated)
	}
	if b, e := os.ReadFile(original); e != nil || string(b) != "<p>original</p>" {
		t.Fatal("old immutable revision lost", string(b), e)
	}
	evt, e := sub.TryRecv()
	v, ok := evt.(events.MockupUpdated)
	if e != nil || !ok || v.AttachmentID != att.ID || v.Format != "html" || v.Content == nil || *v.Content != "<p>edited</p>" {
		t.Fatal(evt, e)
	}
	files, _ := os.ReadDir(filepath.Dir(original))
	_, e = media.PublishContent(ctx, att, []byte("stale"), true, att.MetaJSON)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatal("CAS stale publish accepted", e)
	}
	after, _ := os.ReadDir(filepath.Dir(original))
	if len(after) != len(files) {
		t.Fatal("failed staged revision leaked", len(files), len(after))
	}
	if e = media.Delete(ctx, updated); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(dir, updated.StoragePath)); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if _, e = os.Stat(original); e != nil {
		t.Fatal("source retains prior revisions until story cleanup", e)
	}
}
func TestMediaActualReadRefusesLexicalAndCanonicalEscapes(t *testing.T) {
	o, _ := runtimeFixture(t)
	repo := o.Repository
	bus, _ := events.NewBus(8)
	defer bus.Close()
	dir := t.TempDir()
	media, e := NewMediaService(MediaOptions{Store: o.Store, Repository: repo, Events: bus, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if e = os.WriteFile(outside, []byte("never serve"), 0600); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(dir, AttachmentRoot)
	if e = os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(root, "link")); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"../private", outside, "product/attachments/link"} {
		_, e = media.Read(context.Background(), productrepo.ProductAttachment{ID: "owned", StoragePath: path})
		var c core.Error
		if !errors.As(e, &c) || c.Kind != core.Forbidden {
			t.Fatal(path, e)
		}
	}
	if _, e = media.Upload(context.Background(), "missing", "owner", AttachmentUpload{Mime: "bad"}); e == nil || strings.Contains(e.Error(), "disallowed") {
		t.Fatal("story lookup must precede MIME validation", e)
	}
}
func TestMediaDeleteUsesSourceUnlinkRatherThanRemovingDirectory(t *testing.T) {
	o, _ := runtimeFixture(t)
	bus, _ := events.NewBus(8)
	defer bus.Close()
	dir := t.TempDir()
	media, e := NewMediaService(MediaOptions{Store: o.Store, Repository: o.Repository, Events: bus, DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	story, e := o.Repository.CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Title: "Directory root", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	relative := AttachmentRoot + "/" + story.ID + "/directory"
	full := filepath.Join(dir, relative)
	if e = os.MkdirAll(full, 0700); e != nil {
		t.Fatal(e)
	}
	a, e := o.Repository.CreateAttachment(context.Background(), productrepo.NewAttachment{StoryID: story.ID, WorkspaceID: "ws", Filename: "directory", Mime: "text/plain", StoragePath: relative, Source: "user", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if e = media.Delete(context.Background(), a); e != nil {
		t.Fatal(e)
	}
	if stat, e := os.Stat(full); e != nil || !stat.IsDir() {
		t.Fatal("source remove_file must not remove directory", stat, e)
	}
	if row, e := o.Repository.GetAttachment(context.Background(), a.ID); e != nil || row != nil {
		t.Fatal(row, e)
	}
}
