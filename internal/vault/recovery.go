package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	hexencoding "encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const recoveryGitignore = "# Otto recovery data (private note history / deleted notes): never commit.\n*\n"
const recoveryBlobs = ".otto-history/.blobs"
const coalesceWindow = 300 * time.Second
const openRevisionsCap = 4096

// Mirrors the source index meta-read regression counter. Increment only when
// an unknown revision actually needs its metadata probed.
var recoveryIndexMetaReads atomic.Uint64

type pendingRevision struct {
	revision   VaultRevision
	coalesce   bool
	opened     time.Time
	superseded *string
}
type recoveryKey struct{ root, path string }
type openRevision struct {
	revision    VaultRevision
	opened      time.Time
	coalescable bool
}

var recoveryState = struct {
	sync.Mutex
	open    map[recoveryKey]openRevision
	paths   map[string]map[string]string
	ignored map[recoveryKey]bool
}{open: map[recoveryKey]openRevision{}, paths: map[string]map[string]string{}, ignored: map[recoveryKey]bool{}}

func digest(raw []byte) string { sum := sha256.Sum256(raw); return hexencoding.EncodeToString(sum[:]) }
func validRecoveryID(id string) error {
	valid := len(id) > 0 && len(id) <= 100
	for _, b := range []byte(id) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-') {
			valid = false
			break
		}
	}
	if !valid {
		return core.Error{Kind: core.Invalid, Detail: "invalid recovery entry id"}
	}
	return nil
}
func ignoreRecoveryDir(root, dir string) {
	key := recoveryKey{root, dir}
	recoveryState.Lock()
	known := recoveryState.ignored[key]
	recoveryState.Unlock()
	if known {
		if st, e := os.Lstat(joinPath(root, dir+"/.gitignore")); e == nil && st.Mode().IsRegular() {
			return
		}
	}
	done := createRecoveryIgnore(root, dir)
	recoveryState.Lock()
	recoveryState.ignored[key] = done
	recoveryState.Unlock()
}
func prepareRevision(root, path string, before, after []byte, reason string, coalesce bool) (*pendingRevision, error) {
	if before != nil && bytes.Equal(before, after) {
		return nil, nil
	}
	ignoreRecoveryDir(root, ".otto-history")
	var beforeHash *string
	if before != nil {
		h := digest(before)
		beforeHash = &h
	}
	afterHash := digest(after)
	key := recoveryKey{root, path}
	recoveryState.Lock()
	last, ok := recoveryState.open[key]
	recoveryState.Unlock()
	if ok && coalesce && last.coalescable && last.revision.Reason == reason && time.Since(last.opened) < coalesceWindow && beforeHash != nil && *beforeHash == last.revision.AfterHash {
		rev := last.revision
		superseded := rev.AfterHash
		rev.AfterHash = afterHash
		rev.Committed = false
		if e := writeLight(root, ".otto-history/"+rev.ID+"/a-"+afterHash, after); e != nil {
			return nil, e
		}
		return &pendingRevision{rev, coalesce, last.opened, &superseded}, nil
	}
	rev := VaultRevision{ID: core.NewID(), Path: path, CreatedAt: chronotime.Now().RFC3339(), BeforeHash: beforeHash, AfterHash: afterHash, Reason: reason}
	var linkFrom *string
	if ok && beforeHash != nil && *beforeHash == last.revision.AfterHash {
		s := ".otto-history/" + last.revision.ID + "/a-" + last.revision.AfterHash
		linkFrom = &s
	}
	if beforeHash != nil {
		if e := writeBlob(root, *beforeHash, before, linkFrom); e != nil {
			return nil, e
		}
	}
	if e := writeLight(root, ".otto-history/"+rev.ID+"/a-"+afterHash, after); e != nil {
		return nil, e
	}
	return &pendingRevision{revision: rev, coalesce: coalesce, opened: time.Now()}, nil
}
func commitRevision(root string, pending *pendingRevision) error {
	if pending == nil {
		return nil
	}
	rev := pending.revision
	rev.Committed = true
	raw, e := json.Marshal(rev)
	if e != nil {
		return e
	}
	if e = writeLight(root, ".otto-history/"+rev.ID+"/meta.json", raw); e != nil {
		return e
	}
	if pending.superseded != nil && *pending.superseded != rev.AfterHash {
		unlinkRecovery(root, ".otto-history/"+rev.ID+"/a-"+*pending.superseded)
	}
	recoveryState.Lock()
	defer recoveryState.Unlock()
	if len(recoveryState.open) > openRevisionsCap {
		for k, v := range recoveryState.open {
			if time.Since(v.opened) >= coalesceWindow {
				delete(recoveryState.open, k)
			}
		}
	}
	recoveryState.open[recoveryKey{root, rev.Path}] = openRevision{rev, pending.opened, pending.coalesce}
	return nil
}
func recoveryRead(ctx context.Context, root, rel string) ([]byte, error) {
	fd, name, e := textParent(root, rel)
	if e != nil {
		return nil, e
	}
	defer closeFD(fd)
	raw, e := textFileBytes(ctx, fd, name)
	if e != nil {
		return nil, e
	}
	if raw == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "recovery entry no longer exists"}
	}
	return raw, nil
}
func recoveryNames(root, dir string) ([]string, error) {
	if _, e := os.Stat(joinPath(root, dir)); e != nil {
		return []string{}, nil
	}
	fd, _, e := textParent(root, dir+"/entry")
	if e != nil {
		return nil, e
	}
	defer closeFD(fd)
	rows, e := os.ReadDir(joinPath(root, dir))
	if e != nil {
		return nil, dbError("read recovery directory", e)
	}
	out := []string{}
	for _, row := range rows {
		name := lossyUTF8([]byte(row.Name()))
		trim := name
		for strings.HasSuffix(trim, ".json") {
			trim = strings.TrimSuffix(trim, ".json")
		}
		if validRecoveryID(trim) == nil {
			out = append(out, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

var revisionSchema = serdejson.Schema{Name: "VaultRevision", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "path", Kind: serdejson.String, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true}, {Name: "before_hash", Kind: serdejson.String, Nullable: true}, {Name: "after_hash", Kind: serdejson.String, Required: true}, {Name: "reason", Kind: serdejson.String, Required: true}, {Name: "committed", Kind: serdejson.Bool, Required: true},
}}

func decodeRevision(raw []byte) (VaultRevision, error) {
	fields, e := serdejson.Parse(raw, revisionSchema)
	if e != nil {
		return VaultRevision{}, core.Error{Kind: core.Invalid, Detail: "invalid revision record: " + e.Error()}
	}
	var rev VaultRevision
	_ = json.Unmarshal(fields["id"], &rev.ID)
	_ = json.Unmarshal(fields["path"], &rev.Path)
	_ = json.Unmarshal(fields["created_at"], &rev.CreatedAt)
	_ = json.Unmarshal(fields["before_hash"], &rev.BeforeHash)
	_ = json.Unmarshal(fields["after_hash"], &rev.AfterHash)
	_ = json.Unmarshal(fields["reason"], &rev.Reason)
	_ = json.Unmarshal(fields["committed"], &rev.Committed)
	return rev, nil
}

type pathIndexLine struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

var pathIndexSchema = serdejson.Schema{Name: "PathIndexLine", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "path", Kind: serdejson.String, Required: true}}}

func revisionPaths(root string, names []string) (map[string]string, error) {
	recoveryState.Lock()
	cached, ok := recoveryState.paths[root]
	complete := ok
	for _, n := range names {
		if _, found := cached[n]; !found {
			complete = false
			break
		}
	}
	recoveryState.Unlock()
	if complete {
		return cached, nil
	}
	paths := map[string]string{}
	if ok {
		for k, v := range cached {
			paths[k] = v
		}
	} else {
		raw, e := recoveryReadSync(root, ".otto-history/.path-index.jsonl")
		if e != nil {
			return nil, e
		}
		for _, line := range bytes.Split(raw, []byte{'\n'}) {
			if fields, e := serdejson.Parse(line, pathIndexSchema); e == nil {
				var id, path string
				_ = json.Unmarshal(fields["id"], &id)
				_ = json.Unmarshal(fields["path"], &path)
				paths[id] = path
			}
		}
	}
	learned := []pathIndexLine{}
	for _, name := range names {
		if _, ok := paths[name]; ok {
			continue
		}
		recoveryIndexMetaReads.Add(1)
		raw, e := recoveryReadSync(root, ".otto-history/"+name+"/meta.json")
		if e != nil {
			return nil, e
		}
		if raw == nil {
			continue
		}
		rev, e := decodeRevision(raw)
		if e != nil {
			continue
		}
		paths[name] = rev.Path
		learned = append(learned, pathIndexLine{name, rev.Path})
	}
	appendPathIndex(root, learned)
	recoveryState.Lock()
	recoveryState.paths[root] = paths
	recoveryState.Unlock()
	return paths, nil
}
func revisionIDs(root string, path, before *string, limit int) ([]string, error) {
	names, e := recoveryNames(root, ".otto-history")
	if e != nil {
		return nil, e
	}
	paths, e := revisionPaths(root, names)
	if e != nil {
		return nil, e
	}
	out := []string{}
	for _, n := range names {
		p, found := paths[n]
		if found && (before == nil || n < *before) && (path == nil || p == *path) {
			out = append(out, n)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}
func (e *Engine) Revisions(ctx context.Context, ws string, id int64, path *string) ([]VaultRevision, error) {
	return e.RevisionsPage(ctx, ws, id, path, nil)
}
func (e *Engine) RevisionsPage(ctx context.Context, ws string, id int64, path, before *string) ([]VaultRevision, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	if before != nil {
		if err = validRecoveryID(*before); err != nil {
			return nil, err
		}
	}
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return nil, err
	}
	if path != nil {
		if _, err = checkRel(*path); err != nil {
			return nil, err
		}
	}
	ids, err := revisionIDs(v.RootPath, path, before, 200)
	if err != nil {
		return nil, err
	}
	out := []VaultRevision{}
	for _, name := range ids {
		raw, err := recoveryRead(ctx, v.RootPath, ".otto-history/"+name+"/meta.json")
		if err != nil {
			var ce core.Error
			if errors.As(err, &ce) && ce.Kind == core.NotFound {
				continue
			}
			return nil, err
		}
		rev, err := decodeRevision(raw)
		if err != nil {
			return nil, err
		}
		if path == nil || *path == rev.Path {
			out = append(out, rev)
		}
		if len(out) == 200 {
			break
		}
	}
	return out, nil
}
func revisionBody(ctx context.Context, root, dir, legacy, sha string) ([]byte, error) {
	for _, rel := range []string{dir + "/" + legacy, dir + "/a-" + sha, recoveryBlobs + "/" + sha} {
		raw, e := recoveryRead(ctx, root, rel)
		if e == nil {
			return raw, nil
		}
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.NotFound {
			return nil, e
		}
	}
	return nil, core.Error{Kind: core.NotFound, Detail: "recovery entry no longer exists"}
}
func (e *Engine) Revision(ctx context.Context, ws string, id int64, entry string) (VaultRevisionDetail, error) {
	done, err := e.admit()
	if err != nil {
		return VaultRevisionDetail{}, err
	}
	defer done()
	return e.revision(ctx, ws, id, entry)
}
func (e *Engine) revision(ctx context.Context, ws string, id int64, entry string) (VaultRevisionDetail, error) {
	var out VaultRevisionDetail
	if err := validRecoveryID(entry); err != nil {
		return out, err
	}
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return out, err
	}
	dir := ".otto-history/" + entry
	raw, err := recoveryRead(ctx, v.RootPath, dir+"/meta.json")
	if err != nil {
		return out, err
	}
	rev, err := decodeRevision(raw)
	if err != nil {
		return out, err
	}
	var before *string
	if rev.BeforeHash != nil {
		raw, err = revisionBody(ctx, v.RootPath, dir, "before", *rev.BeforeHash)
		if err != nil {
			return out, err
		}
		if !utf8.Valid(raw) {
			return out, core.Error{Kind: core.Invalid, Detail: "revision contains non-UTF-8 content"}
		}
		s := string(raw)
		before = &s
	}
	raw, err = revisionBody(ctx, v.RootPath, dir, "after", rev.AfterHash)
	if err != nil {
		return out, err
	}
	if !utf8.Valid(raw) {
		return out, core.Error{Kind: core.Invalid, Detail: "revision contains non-UTF-8 content"}
	}
	after := string(raw)
	if before != nil && (rev.BeforeHash == nil || digest([]byte(*before)) != *rev.BeforeHash) || digest(raw) != rev.AfterHash {
		return out, core.Error{Kind: core.Conflict, Detail: "revision content failed its checksum; restore was refused"}
	}
	return VaultRevisionDetail{Revision: rev, Before: before, After: after}, nil
}
