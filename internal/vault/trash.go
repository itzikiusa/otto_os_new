package vault

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"sort"
	"strings"
	"time"
)

func (e *Engine) rescanAfterMutation(ctx context.Context, id int64) {
	if err := e.scan(ctx, id); err != nil {
		e.options.Logger.Warn("vault rescan after mutation failed; retrying in background", "vault", id, "error", err)
		e.KickScan(id)
	}
}
func (e *Engine) CreateFolder(ctx context.Context, ws string, id int64, path string) error {
	done, err := e.admit()
	if err != nil {
		return err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return err
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return err
	}
	defer unlock()
	rel, err := checkRel(path)
	if err != nil {
		return err
	}
	abs, err := e.absGuarded(v.RootPath, rel)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(abs, 0755); err != nil {
		return dbError("mkdir", err)
	}
	e.generation(id).Add(1)
	e.KickScan(id)
	return nil
}
func recordTrash(root string, entry VaultTrashEntry) error {
	ignoreRecoveryDir(root, ".trash")
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	return recoveryWrite(root, ".trash/.otto-index/"+entry.ID+".json", raw)
}
func (e *Engine) DeleteNote(ctx context.Context, ws string, id int64, path string) error {
	done, err := e.admit()
	if err != nil {
		return err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return err
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return err
	}
	defer unlock()
	rel, err := checkRel(path)
	if err != nil {
		return err
	}
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return err
	}
	release, err := s.lockPublication(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	s.mutated([]string{rel})
	abs, err := e.absGuarded(v.RootPath, rel)
	if err != nil {
		return err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return core.Error{Kind: core.NotFound, Detail: "note " + rel}
	}
	stored := rel
	if _, err = os.Stat(joinPath(v.RootPath, ".trash/"+stored)); err == nil {
		stored = rel + "-" + core.NewID()
	}
	kind := "file"
	if st.IsDir() {
		kind = "dir"
	}
	entry := VaultTrashEntry{ID: core.NewID(), OriginalPath: rel, StoredPath: stored, DeletedAt: chronotime.Now().RFC3339(), Kind: kind}
	if err = recordTrash(v.RootPath, entry); err != nil {
		return err
	}
	src, sn, err := textParent(v.RootPath, rel)
	if err != nil {
		return err
	}
	defer closeFD(src)
	dst, dn, err := textParent(v.RootPath, ".trash/"+stored)
	if err != nil {
		return err
	}
	defer closeFD(dst)
	if err = moveNoReplace(src, sn, dst, dn); err != nil {
		return dbError("trash move", err)
	}
	release()
	release = nil
	e.rescanAfterMutation(ctx, id)
	return nil
}

var trashSchema = serdejson.Schema{Name: "VaultTrashEntry", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "original_path", Kind: serdejson.String, Required: true}, {Name: "stored_path", Kind: serdejson.String, Required: true}, {Name: "deleted_at", Kind: serdejson.String, Required: true}, {Name: "kind", Kind: serdejson.String, Required: true}}}

func decodeTrash(raw []byte) (VaultTrashEntry, error) {
	f, err := serdejson.Parse(raw, trashSchema)
	if err != nil {
		return VaultTrashEntry{}, core.Error{Kind: core.Invalid, Detail: "invalid trash record: " + err.Error()}
	}
	var out VaultTrashEntry
	for name, dst := range map[string]*string{"id": &out.ID, "original_path": &out.OriginalPath, "stored_path": &out.StoredPath, "deleted_at": &out.DeletedAt, "kind": &out.Kind} {
		_ = json.Unmarshal(f[name], dst)
	}
	return out, nil
}
func legacyTrashEntries(items []WalkEntry, covered map[string]bool) []VaultTrashEntry {
	out := []VaultTrashEntry{}
	for _, item := range items {
		skip := covered[item.Rel]
		if !skip {
			for i, b := range []byte(item.Rel) {
				if b == '/' && covered[item.Rel[:i]] {
					skip = true
					break
				}
			}
		}
		if skip {
			continue
		}
		stamp, _ := chronotime.FromTime(time.Unix(0, item.MtimeNS))
		out = append(out, VaultTrashEntry{ID: "legacy-" + digest([]byte(item.Rel)), OriginalPath: item.Rel, StoredPath: item.Rel, DeletedAt: stamp.RFC3339(), Kind: "file"})
	}
	return out
}
func (e *Engine) TrashEntries(ctx context.Context, ws string, id int64) ([]VaultTrashEntry, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	return e.trashEntries(ctx, ws, id)
}
func (e *Engine) trashEntries(ctx context.Context, ws string, id int64) ([]VaultTrashEntry, error) {
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return nil, err
	}
	names, err := recoveryNames(v.RootPath, ".trash/.otto-index")
	if err != nil {
		return nil, err
	}
	out := []VaultTrashEntry{}
	covered := map[string]bool{}
	for _, name := range names {
		raw, err := recoveryRead(ctx, v.RootPath, ".trash/.otto-index/"+name)
		if err != nil {
			return nil, err
		}
		entry, err := decodeTrash(raw)
		if err != nil {
			return nil, err
		}
		if _, err = checkRel(entry.StoredPath); err != nil {
			return nil, err
		}
		if _, err = os.Lstat(joinPath(v.RootPath, ".trash/"+entry.StoredPath)); err == nil {
			out = append(out, entry)
			covered[entry.StoredPath] = true
		}
	}
	trashRoot := joinPath(v.RootPath, ".trash")
	if _, err = os.Stat(trashRoot); err == nil {
		fd, _, err := textParent(v.RootPath, ".trash/entry")
		if err != nil {
			return nil, err
		}
		closeFD(fd)
		walk, err := walkWithPolicy(trashRoot, e.policy())
		if err != nil {
			return nil, dbError("list legacy trash", err)
		}
		items := append(walk.Notes, walk.Files...)
		out = append(out, legacyTrashEntries(items, covered)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeletedAt > out[j].DeletedAt })
	return out, nil
}
func (e *Engine) RestoreTrash(ctx context.Context, ws string, id int64, entry string, destination *string) (string, error) {
	done, err := e.admit()
	if err != nil {
		return "", err
	}
	defer done()
	if err = validRecoveryID(entry); err != nil {
		return "", err
	}
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return "", err
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return "", err
	}
	defer unlock()
	manifest := ".trash/.otto-index/" + entry + ".json"
	legacy := strings.HasPrefix(entry, "legacy-")
	var item VaultTrashEntry
	if legacy {
		items, err := e.trashEntries(ctx, ws, id)
		if err != nil {
			return "", err
		}
		found := false
		for _, v := range items {
			if v.ID == entry {
				item = v
				found = true
				break
			}
		}
		if !found {
			return "", core.Error{Kind: core.NotFound, Detail: "trash entry no longer exists"}
		}
	} else {
		raw, err := recoveryRead(ctx, v.RootPath, manifest)
		if err != nil {
			return "", err
		}
		item, err = decodeTrash(raw)
		if err != nil {
			return "", err
		}
	}
	if _, err = checkRel(item.StoredPath); err != nil {
		return "", err
	}
	target := item.OriginalPath
	if destination != nil {
		target = *destination
	}
	dest, err := checkRel(target)
	if err != nil {
		return "", err
	}
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return "", err
	}
	release, err := s.lockPublication(ctx)
	if err != nil {
		return "", err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	s.mutated([]string{dest})
	src, sn, err := textParent(v.RootPath, ".trash/"+item.StoredPath)
	if err != nil {
		return "", err
	}
	defer closeFD(src)
	dst, dn, err := textParent(v.RootPath, dest)
	if err != nil {
		return "", err
	}
	defer closeFD(dst)
	if err = moveNoReplace(src, sn, dst, dn); err != nil {
		if os.IsExist(err) {
			return "", core.Error{Kind: core.Conflict, Detail: "target exists: " + dest + "; choose another destination"}
		}
		if os.IsNotExist(err) {
			return "", core.Error{Kind: core.NotFound, Detail: "trash entry no longer exists"}
		}
		return "", dbError("restore trash", err)
	}
	if !legacy {
		if err = removeRecovery(v.RootPath, manifest); err != nil {
			return "", dbError("remove restored trash marker", err)
		}
	}
	release()
	release = nil
	e.rescanAfterMutation(ctx, id)
	return dest, nil
}
func (e *Engine) RestoreRevision(ctx context.Context, ws string, id int64, entry, version, ifHash string) error {
	done, err := e.admit()
	if err != nil {
		return err
	}
	defer done()
	detail, err := e.revision(ctx, ws, id, entry)
	if err != nil {
		return err
	}
	content := detail.After
	switch version {
	case "before":
		if detail.Before == nil {
			return core.Error{Kind: core.Invalid, Detail: "this revision created the file; no prior content exists"}
		}
		content = *detail.Before
	case "after":
	default:
		return core.Error{Kind: core.Invalid, Detail: "version must be before or after"}
	}
	if strings.HasSuffix(asciiLower(detail.Revision.Path), ".md") {
		_, err = e.writeNote(ctx, ws, id, detail.Revision.Path, content, &ifHash, false)
	} else {
		_, err = e.writeTextFile(ctx, ws, id, detail.Revision.Path, content, &ifHash)
	}
	return err
}
