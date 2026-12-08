package backupgit

import (
	"bytes"
	"os"
	"otto/internal/backup/archivefs"
	"otto/internal/orderedjson"
	"path/filepath"
	"strings"
	"testing"
)

func sample(t *testing.T) *orderedjson.Object {
	t.Helper()
	v, e := orderedjson.Decode([]byte(`{"archive_format":2,"schema_version":1,"daemon_version":"test","snapshot_at":"now","records":{"settings":[{"key":"theme","value":"dark"}]},"roots":[{"id":"vault","kind":"vault"}],"files":[{"root":"vault","path":"note.md","sha256":"2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824","content_base64":"aGVsbG8="}],"excluded":[],"reconnect":[]}`))
	if e != nil {
		t.Fatal(e)
	}
	return v.(*orderedjson.Object)
}
func TestSnapshotStableTimestampAndSourceOrderedEnvelope(t *testing.T) {
	first, e := SnapshotFromArchive(sample(t))
	if e != nil {
		t.Fatal(e)
	}
	next := sample(t)
	next.Set("snapshot_at", "later")
	second, e := SnapshotFromArchive(next)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(first.ManifestBytes(), second.ManifestBytes()) {
		t.Fatal("capture time changed content identity")
	}
	all := first.AllFiles()
	if string(all[AttributesPath]) != "** -text -filter -ident -working-tree-encoding\n" || string(all[".otto-sync/files/vault/note.md"]) != "hello" {
		t.Fatal(all)
	}
	if got := string(all[".otto-sync/config/settings.json"]); got != "[\n  {\n    \"key\": \"theme\",\n    \"value\": \"dark\"\n  }\n]\n" {
		t.Fatal(got)
	}
	manifest := string(first.ManifestBytes())
	if !strings.HasPrefix(manifest, "{\n  \"sync_format\": 1,\n  \"archive\": {") || !strings.Contains(manifest, `"snapshot_at": "1970-01-01T00:00:00Z"`) || strings.Contains(manifest, "content_base64") {
		t.Fatal(manifest)
	}
	all[AttributesPath][0] = 'x'
	if first.AllFiles()[AttributesPath][0] == 'x' {
		t.Fatal("mutable accessor aliases snapshot")
	}
	if x, _ := sample(t).Get("records"); x == nil {
		t.Fatal("input fixture invalid")
	}
}
func TestSnapshotRoundTripAndChecksumFailure(t *testing.T) {
	dir := t.TempDir()
	s, e := SnapshotFromArchive(sample(t))
	if e != nil {
		t.Fatal(e)
	}
	for p, b := range s.AllFiles() {
		if e = archivefs.GitPublish(dir, p, b, nil); e != nil {
			t.Fatal(e)
		}
	}
	got, e := ReadSnapshot(dir)
	if e != nil {
		t.Fatal(e)
	}
	files, _ := got.Get("files")
	f := files.([]any)[0].(*orderedjson.Object)
	content, _ := f.Get("content_base64")
	if content != "aGVsbG8=" {
		t.Fatal(content)
	}
	records, _ := got.Get("records")
	raw, _ := orderedjson.Marshal(records)
	if string(raw) != `{"settings":[{"key":"theme","value":"dark"}]}` {
		t.Fatal(string(raw))
	}
	if e = os.WriteFile(filepath.Join(dir, ".otto-sync/files/vault/note.md"), []byte("user edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = ReadSnapshot(dir); e == nil || !strings.Contains(e.Error(), "Snapshot checksum mismatch") {
		t.Fatal("edited source accepted", e)
	}
}
func TestSnapshotInvalidPathsEncodingAndDuplicateEntries(t *testing.T) {
	for _, path := range []string{"../outside", "/absolute", "a//b", "a/./b", "a\\b", "a\x7fb"} {
		a := sample(t)
		v, _ := a.Get("files")
		v.([]any)[0].(*orderedjson.Object).Set("path", path)
		if _, e := SnapshotFromArchive(a); e == nil {
			t.Fatal("accepted path", path)
		}
	}
	for _, encoding := range []string{"aGVsbG8=\n", "aGVsbG9=", "notbase64"} {
		a := sample(t)
		v, _ := a.Get("files")
		v.([]any)[0].(*orderedjson.Object).Set("content_base64", encoding)
		if _, e := SnapshotFromArchive(a); e == nil {
			t.Fatal("accepted encoding", encoding)
		}
	}
	a := sample(t)
	v, _ := a.Get("files")
	a.Set("files", append(v.([]any), orderedjson.Clone(v.([]any)[0])))
	if _, e := SnapshotFromArchive(a); e == nil {
		t.Fatal("accepted duplicate")
	}
	a = sample(t)
	r, _ := a.Get("records")
	r.(*orderedjson.Object).Set("bad.table", []any{})
	if _, e := SnapshotFromArchive(a); e == nil {
		t.Fatal("accepted table path")
	}
}
func TestSnapshotMalformedManifestAndSymlinkRefusal(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if e := os.Symlink(outside, filepath.Join(dir, ".otto-sync")); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadSnapshot(dir); e == nil {
		t.Fatal("followed managed root symlink")
	}
	dir = t.TempDir()
	if e := archivefs.GitPublish(dir, ManifestPath, []byte(`{"sync_format":1,"archive":"invalid","entries":{}}`), nil); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadSnapshot(dir); e == nil {
		t.Fatal("malformed metadata accepted")
	}
	dir = t.TempDir()
	if e := os.Mkdir(filepath.Join(dir, ".otto-sync"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadSnapshot(dir); e == nil || !strings.Contains(e.Error(), "without an Otto manifest") {
		t.Fatal(e)
	}
}
