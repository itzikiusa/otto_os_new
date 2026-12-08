package vault

import (
	"context"
	"fmt"
	"math"
	"otto/internal/core"
	"strings"
)

// Rust saturates each arithmetic operation independently, including timestamps
// before the epoch. Scanner signatures intentionally use a different helper.
func writtenMtime(sec, nsec int64) int64 {
	var value int64
	switch {
	case sec > math.MaxInt64/1_000_000_000:
		value = math.MaxInt64
	case sec < math.MinInt64/1_000_000_000:
		value = math.MinInt64
	default:
		value = sec * 1_000_000_000
	}
	if nsec > 0 && value > math.MaxInt64-nsec {
		return math.MaxInt64
	}
	if nsec < 0 && value < math.MinInt64-nsec {
		return math.MinInt64
	}
	return value + nsec
}
func (e *Engine) WriteNote(ctx context.Context, ws string, id int64, path, content string, ifHash *string) (NoteMeta, error) {
	return e.WriteNoteOpts(ctx, ws, id, path, content, ifHash, false)
}
func (e *Engine) WriteNoteOpts(ctx context.Context, ws string, id int64, path, content string, ifHash *string, autosave bool) (NoteMeta, error) {
	done, err := e.admit()
	if err != nil {
		return NoteMeta{}, err
	}
	defer done()
	return e.writeNote(ctx, ws, id, path, content, ifHash, autosave)
}
func (e *Engine) writeNote(ctx context.Context, ws string, id int64, path, content string, ifHash *string, autosave bool) (NoteMeta, error) {
	var out NoteMeta
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return out, err
	}
	rel, err := checkRel(path)
	if err != nil {
		return out, err
	}
	if !strings.HasSuffix(asciiLower(rel), ".md") {
		return out, core.Error{Kind: core.Invalid, Detail: "notes must end in .md"}
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return out, err
	}
	defer unlock()
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return out, err
	}
	prepared, err := e.prep.bytes(ctx, rel, []byte(content), 0)
	if err != nil {
		return out, err
	}
	release, err := s.lockPublication(ctx)
	if err != nil {
		return out, err
	}
	defer release()
	s.cacheMu.RLock()
	ready := s.cache != nil
	s.cacheMu.RUnlock()
	if !ready {
		return out, core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry save"}
	}
	// Source write paths use relative validation and directory capabilities, but
	// omit the extra protected-path guard applied by reads/delete/rename.
	parent, name, err := textParent(v.RootPath, rel)
	if err != nil {
		return out, err
	}
	defer closeFD(parent)
	before, err := textFileBytes(ctx, parent, name)
	if err != nil {
		return out, err
	}
	if ifHash != nil {
		current := ""
		if before != nil {
			current = digest(before)
		}
		if current != *ifHash {
			return out, core.Error{Kind: core.Conflict, Detail: "note changed on disk (hash " + current + ")"}
		}
	}
	revision, err := prepareRevision(v.RootPath, rel, before, []byte(content), "note write", autosave)
	if err != nil {
		return out, err
	}
	s.mutated([]string{rel})
	repair := e.repair(id, s)
	defer repair.finish()
	if err = atomicReplaceAt(parent, name, []byte(content)); err != nil {
		return out, err
	}
	if err = commitRevision(v.RootPath, revision); err != nil {
		return out, err
	}
	_, prepared.Row.MtimeNS, err = writtenMetadata(parent, name, "written note metadata")
	if err != nil {
		return out, err
	}
	if _, err = e.indexPrepared(ctx, id, s, prepared, true); err != nil {
		return out, err
	}
	repair.complete = true
	return e.store.NoteMeta(ctx, id, rel)
}
func (e *Engine) WriteTextFile(ctx context.Context, ws string, id int64, path, content string, ifHash *string) (VaultTextFile, error) {
	done, err := e.admit()
	if err != nil {
		return VaultTextFile{}, err
	}
	defer done()
	return e.writeTextFile(ctx, ws, id, path, content, ifHash)
}
func (e *Engine) writeTextFile(ctx context.Context, ws string, id int64, path, content string, ifHash *string) (VaultTextFile, error) {
	var out VaultTextFile
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return out, err
	}
	rel, err := checkRel(path)
	if err != nil {
		return out, err
	}
	ext := ""
	base := basename(rel)
	if dot := strings.LastIndexByte(base, '.'); dot >= 0 {
		ext = asciiLower(base[dot+1:])
	}
	switch ext {
	case "yaml", "yml", "json", "d2", "mmd", "txt", "csv":
	default:
		return out, core.Error{Kind: core.UnsupportedMedia, Detail: "text artifacts must end in .yaml, .yml, .json, .d2, .mmd, .txt, or .csv (got " + path + ")"}
	}
	if len(content) > int(MaxFTSBytes) {
		return out, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("text artifact is %d bytes; maximum is %d", len(content), MaxFTSBytes)}
	}
	unlock, err := takeGate(ctx, e.writeLock(v.RootPath))
	if err != nil {
		return out, err
	}
	defer unlock()
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return out, err
	}
	release, err := s.lockPublication(ctx)
	if err != nil {
		return out, err
	}
	defer release()
	s.cacheMu.RLock()
	ready := s.cache != nil
	added := false
	if ready {
		_, exists := s.cache.records[rel]
		added = !exists
	}
	s.cacheMu.RUnlock()
	if !ready {
		return out, core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry"}
	}
	parent, name, err := textParent(v.RootPath, rel)
	if err != nil {
		return out, err
	}
	defer closeFD(parent)
	before, err := textFileBytes(ctx, parent, name)
	if err != nil {
		return out, err
	}
	if ifHash != nil {
		current := ""
		if before != nil {
			current = digest(before)
		}
		if current != *ifHash {
			return out, core.Error{Kind: core.Conflict, Detail: "text artifact changed on disk (hash " + current + ")"}
		}
	}
	revision, err := prepareRevision(v.RootPath, rel, before, []byte(content), "artifact write", false)
	if err != nil {
		return out, err
	}
	s.mutated([]string{rel})
	repair := e.repair(id, s)
	defer repair.finish()
	if err = atomicReplaceAt(parent, name, []byte(content)); err != nil {
		return out, err
	}
	if err = commitRevision(v.RootPath, revision); err != nil {
		return out, err
	}
	size, mtime, err := writtenMetadata(parent, name, "written artifact metadata")
	if err != nil {
		return out, err
	}
	if err = e.store.UpsertFile(ctx, id, rel, size, mtime); err != nil {
		return out, err
	}
	s.cacheMu.Lock()
	s.cache.upsert(fileRecord(rel))
	s.cacheMu.Unlock()
	if added {
		if err = e.reconcileLinks(ctx, id, s); err != nil {
			return out, err
		}
	}
	e.generation(id).Add(1)
	repair.complete = true
	return VaultTextFile{Path: rel, Size: int64(len(content)), Hash: digest([]byte(content))}, nil
}
