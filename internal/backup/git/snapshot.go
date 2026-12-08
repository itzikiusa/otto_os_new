// Package backupgit transports the portable archive through an explicitly
// selected local Git repository. Archive selection/sanitation stay in archive.
package backupgit

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/backup/archivefs"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

const Directory = ".otto-sync"
const ManifestPath = ".otto-sync/manifest.json"
const AttributesPath = ".otto-sync/.gitattributes"

func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func conflict(s string) error { return core.Error{Kind: core.Conflict, Detail: s} }
func internal(e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: e.Error()}
}
func digest(b []byte) string { return archivefs.Digest(b) }
func pretty(v any) ([]byte, error) {
	raw, e := orderedjson.Marshal(v)
	if e != nil {
		return nil, internal(e)
	}
	var b bytes.Buffer
	if e = json.Indent(&b, raw, "", "  "); e != nil {
		return nil, internal(e)
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}
func segment(s string) error {
	if s == "" {
		return invalid("Invalid snapshot identifier")
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return invalid("Invalid snapshot identifier")
		}
	}
	return nil
}
func relative(s string) error {
	if s == "" || strings.Contains(s, "\\") || strings.HasPrefix(s, "/") {
		return invalid("Invalid snapshot relative path")
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return invalid("Invalid snapshot relative path")
		}
	}
	for _, p := range strings.Split(s, "/") {
		if p == "" || p == "." || p == ".." {
			return invalid("Invalid snapshot relative path")
		}
	}
	return nil
}
func safePath(root, path string) (string, error) {
	if e := relative(path); e != nil {
		return "", e
	}
	if path != Directory && !strings.HasPrefix(path, Directory+"/") {
		return "", invalid("Path is outside the managed snapshot")
	}
	current := root
	for _, p := range strings.Split(path, "/") {
		current = filepath.Join(current, p)
		st, e := os.Lstat(current)
		if e == nil && st.Mode()&os.ModeSymlink != 0 {
			return "", conflict("Snapshot paths must not contain symlinks")
		}
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return "", internal(e)
		}
	}
	return current, nil
}
func object(v any) (*orderedjson.Object, bool) {
	o, ok := v.(*orderedjson.Object)
	return o, ok && o != nil
}
func field(o *orderedjson.Object, key string) any { v, _ := o.Get(key); return v }
func str(v any) (string, bool)                    { s, ok := v.(string); return s, ok }
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func copyBytesMap(in map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = bytes.Clone(v)
	}
	return out
}

type Snapshot struct {
	files    map[string][]byte
	manifest []byte
}

func (s *Snapshot) ManifestBytes() []byte { return bytes.Clone(s.manifest) }
func (s *Snapshot) AllFiles() map[string][]byte {
	out := copyBytesMap(s.files)
	out[ManifestPath] = bytes.Clone(s.manifest)
	return out
}

// SnapshotFromArchive consumes a private clone of a source serde_json Value.
// Typed StateArchive.Value may be passed directly to preserve numeric bits.
func SnapshotFromArchive(value any) (*Snapshot, error) {
	a, ok := object(orderedjson.Clone(value))
	if !ok {
		return nil, invalid("Invalid archive")
	}
	a.Set("snapshot_at", "1970-01-01T00:00:00Z")
	rv, _ := a.Remove("records")
	records, ok := object(rv)
	if !ok {
		return nil, invalid("Archive records are missing")
	}
	files := map[string][]byte{AttributesPath: []byte("** -text -filter -ident -working-tree-encoding\n")}
	var failure error
	records.Range(func(table string, rows any) bool {
		if failure = segment(table); failure != nil {
			return false
		}
		var b []byte
		b, failure = pretty(rows)
		if failure != nil {
			return false
		}
		files[Directory+"/config/"+table+".json"] = b
		return true
	})
	if failure != nil {
		return nil, failure
	}
	documents, ok := field(a, "files").([]any)
	if !ok {
		return nil, invalid("Archive files are missing")
	}
	for _, doc := range documents {
		f, ok := object(doc)
		if !ok {
			return nil, invalid("Missing file root")
		}
		root, ok := str(field(f, "root"))
		if !ok {
			return nil, invalid("Missing file root")
		}
		path, ok := str(field(f, "path"))
		if !ok {
			return nil, invalid("Missing file path")
		}
		if e := segment(root); e != nil {
			return nil, e
		}
		if e := relative(path); e != nil {
			return nil, e
		}
		target := Directory + "/files/" + root + "/" + path
		encoded, ok := str(field(f, "content_base64"))
		if !ok {
			return nil, invalid("Missing file contents")
		}
		content, e := archivefs.DecodeBase64(encoded)
		if e != nil {
			return nil, invalid("Invalid file encoding")
		}
		hash, _ := str(field(f, "sha256"))
		if hash != digest(content) {
			return nil, invalid("Archive file checksum mismatch")
		}
		if _, exists := files[target]; exists {
			return nil, invalid("Duplicate snapshot file")
		}
		files[target] = content
		f.Remove("content_base64")
	}
	total := 0
	for _, b := range files {
		total += len(b)
		if len(b) > archivefs.MaxFileBytes {
			return nil, invalid("Snapshot exceeds file count or size limits")
		}
	}
	if len(files) > archivefs.MaxEntries || total > archivefs.MaxArchiveBytes {
		return nil, invalid("Snapshot exceeds file count or size limits")
	}
	entries := orderedjson.New()
	for _, p := range sortedKeys(files) {
		entries.Set(p, digest(files[p]))
	}
	m := orderedjson.New()
	m.Set("sync_format", uint64(1))
	m.Set("archive", a)
	m.Set("entries", entries)
	encoded, e := pretty(m)
	if e != nil {
		return nil, e
	}
	if len(encoded) > archivefs.MaxFileBytes || len(encoded)+total > archivefs.MaxArchiveBytes {
		return nil, invalid("Snapshot manifest or total exceeds size limits")
	}
	return &Snapshot{files: files, manifest: encoded}, nil
}

type manifest struct {
	archive any
	entries map[string]string
}

func decodeManifest(raw []byte) (*manifest, error) {
	schema := serdejson.Schema{Name: "Manifest", Fields: []serdejson.Field{{Name: "sync_format", Kind: serdejson.Uint32, Required: true}, {Name: "archive", Kind: serdejson.Value, Required: true}, {Name: "entries", Kind: serdejson.Map, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
	fields, e := serdejson.Parse(raw, schema)
	if e != nil {
		return nil, invalid("Invalid Git snapshot manifest")
	}
	var version uint32
	_ = json.Unmarshal(fields["sync_format"], &version)
	entries := map[string]string{}
	if e := json.Unmarshal(fields["entries"], &entries); e != nil {
		return nil, invalid("Invalid Git snapshot manifest")
	}
	if len(entries) > archivefs.MaxEntries {
		return nil, invalid("Snapshot has too many files")
	}
	if version != 1 {
		return nil, invalid("Unsupported Git snapshot format")
	}
	a, err := orderedjson.Decode(fields["archive"])
	if err != nil {
		return nil, invalid("Invalid Git snapshot manifest")
	}
	return &manifest{archive: a, entries: entries}, nil
}
func existingManifest(repo string) (*manifest, error) {
	path, e := safePath(repo, ManifestPath)
	if e != nil {
		return nil, e
	}
	if _, e = os.Stat(path); errors.Is(e, os.ErrNotExist) {
		dir, e := safePath(repo, Directory)
		if e != nil {
			return nil, e
		}
		if _, e = os.Stat(dir); e == nil {
			return nil, conflict(".otto-sync already exists without an Otto manifest; choose another repository or move that directory")
		}
		return nil, nil
	}
	raw, e := archivefs.Read(repo, ManifestPath)
	if e != nil {
		return nil, e
	}
	if raw == nil {
		return nil, conflict("Snapshot manifest disappeared")
	}
	m, e := decodeManifest(raw)
	if e != nil {
		return nil, e
	}
	for _, p := range sortedKeys(m.entries) {
		if _, e = safePath(repo, p); e != nil {
			return nil, e
		}
		if p == ManifestPath || !(p == AttributesPath || strings.HasPrefix(p, Directory+"/config/") || strings.HasPrefix(p, Directory+"/files/")) || len(m.entries[p]) != 64 {
			return nil, invalid("Invalid managed manifest entry")
		}
	}
	return m, nil
}
func ReadSnapshot(repo string) (*orderedjson.Object, error) {
	m, e := existingManifest(repo)
	if e != nil {
		return nil, e
	}
	if m == nil {
		return nil, invalid("This repository has no Otto snapshot")
	}
	files := map[string][]byte{}
	total := 0
	for _, p := range sortedKeys(m.entries) {
		if _, e = safePath(repo, p); e != nil {
			return nil, e
		}
		b, e := archivefs.Read(repo, p)
		if e != nil {
			return nil, e
		}
		if b == nil {
			return nil, conflict("Snapshot file is missing")
		}
		total += len(b)
		if total > archivefs.MaxArchiveBytes {
			return nil, invalid("Snapshot exceeds 256 MiB")
		}
		if digest(b) != m.entries[p] {
			return nil, conflict("Snapshot checksum mismatch: " + p)
		}
		files[p] = b
	}
	records := orderedjson.New()
	for _, p := range sortedKeys(files) {
		if table, yes := strings.CutPrefix(p, Directory+"/config/"); yes && strings.HasSuffix(table, ".json") {
			table = strings.TrimSuffix(table, ".json")
			if e = segment(table); e != nil {
				return nil, e
			}
			v, e := orderedjson.Decode(files[p])
			if e != nil {
				return nil, invalid("Invalid snapshot config JSON")
			}
			records.Set(table, v)
		}
	}
	a, ok := object(m.archive)
	if !ok {
		return nil, invalid("Snapshot archive metadata must be an object")
	}
	a.Set("records", records)
	documents, ok := field(a, "files").([]any)
	if !ok {
		return nil, invalid("Missing file list")
	}
	for _, doc := range documents {
		f, ok := object(doc)
		if !ok {
			return nil, invalid("Missing file root")
		}
		root, ok := str(field(f, "root"))
		if !ok {
			return nil, invalid("Missing file root")
		}
		path, ok := str(field(f, "path"))
		if !ok {
			return nil, invalid("Missing file path")
		}
		b, ok := files[Directory+"/files/"+root+"/"+path]
		if !ok {
			return nil, invalid("Document missing from snapshot manifest")
		}
		f.Set("content_base64", base64.StdEncoding.EncodeToString(b))
	}
	return a, nil
}
