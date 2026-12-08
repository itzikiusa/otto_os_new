package vault

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"otto/internal/rusthash"
	"strings"
	"time"
)

func (e *Engine) Scan(ctx context.Context, id int64) error {
	done, err := e.admit()
	if err != nil {
		return err
	}
	defer done()
	return e.scan(ctx, id)
}
func (e *Engine) scan(ctx context.Context, id int64) error {
	unlock, err := takeGate(ctx, e.scanLock(id))
	if err != nil {
		return err
	}
	defer unlock()
	v, err := e.store.GetVault(ctx, id)
	if err != nil {
		return err
	}
	if info, err := os.Stat(v.RootPath); err != nil || !info.IsDir() {
		e.mu.Lock()
		delete(e.quiet, id)
		e.mu.Unlock()
		message := "vault root missing: " + v.RootPath
		if err = e.store.SetScanState(ctx, id, "error: "+message, false); err != nil {
			return err
		}
		return core.Error{Kind: core.Conflict, Detail: message}
	}
	e.mu.Lock()
	quiet := e.quiet[id]
	e.mu.Unlock()
	if !quiet {
		if err = e.store.SetScanState(ctx, id, "scanning", false); err != nil {
			return err
		}
	}
	before := e.generation(id).Load()
	err = e.scanInner(ctx, id, v.RootPath)
	if err == nil {
		if !quiet || e.generation(id).Load() != before {
			if err = e.store.SetScanState(ctx, id, "idle", true); err != nil {
				return err
			}
		}
		e.mu.Lock()
		e.quiet[id] = true
		e.mu.Unlock()
		e.lastScan(id).Store(time.Now().Unix())
	} else {
		e.mu.Lock()
		delete(e.quiet, id)
		e.mu.Unlock()
		_ = e.store.SetScanState(ctx, id, "error: "+err.Error(), false)
	}
	return err
}
func graphSig(n PreparedNote) uint64 {
	h := rusthash.New()
	h.Str(n.Row.Title)
	h.OptionString(n.Row.OKFType)
	h.Bool(n.Row.Reserved)
	h.Str(n.Row.TagsJSON)
	for _, link := range n.Links {
		h.Str(link.RawTarget)
	}
	return h.Finish()
}
func (e *Engine) repair(id int64, s *indexState) *publicationRepair {
	return &publicationRepair{engine: e, id: id, state: s}
}

type publicationRepair struct {
	engine   *Engine
	id       int64
	state    *indexState
	complete bool
}

func (r *publicationRepair) finish() {
	if !r.complete {
		r.state.invalidate()
		r.state.linksDirty.Store(true)
		r.engine.lastScan(r.id).Store(0)
		r.engine.graphGeneration(r.id).Add(1)
	}
}
func (e *Engine) indexPrepared(ctx context.Context, id int64, s *indexState, n PreparedNote, reconcileAdded bool) (bool, error) {
	if err := s.checkActive(); err != nil {
		return false, err
	}
	s.cacheMu.RLock()
	ix := s.cache
	if ix == nil {
		s.cacheMu.RUnlock()
		return false, core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry"}
	}
	old, exists := ix.records[n.Row.Path]
	var oldSig *uint64
	if exists {
		oldSig = clonePtr(old.GraphSig)
	}
	resolver := ix.resolver
	if !exists && reconcileAdded {
		resolver = resolver.Clone()
		resolver.Insert(n.Row.Path)
	}
	for i := range n.Links {
		n.Links[i].DstPath = resolver.Resolve(n.Row.Path, n.Links[i].RawTarget)
	}
	s.cacheMu.RUnlock()
	incoming := []LinkDestination{}
	if !exists && reconcileAdded {
		stem := strings.TrimSuffix(asciiLower(basename(n.Row.Path)), ".md")
		plain := stem != ""
		for _, b := range []byte(stem) {
			plain = plain && ((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || strings.ContainsRune("-_.", rune(b)))
		}
		var rows []LinkRow
		var err error
		if plain {
			rows, err = e.store.LinksMentioning(ctx, id, stem)
		} else {
			rows, err = e.store.AllLinksFull(ctx, id)
		}
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			if row.Source == n.Row.Path {
				continue
			}
			next := resolver.Resolve(row.Source, row.Raw)
			if !equalStringPtr(next, row.Destination) {
				incoming = append(incoming, LinkDestination{row.RowID, next})
			}
		}
	}
	if !exists && !reconcileAdded {
		s.linksDirty.Store(true)
	}
	sig := graphSig(n)
	graphChanged := !exists || oldSig == nil || *oldSig != sig || len(incoming) > 0
	record := noteRecord(n.Row)
	record.GraphSig = &sig
	repair := e.repair(id, s)
	defer repair.finish()
	if err := e.store.indexNote(ctx, id, n, incoming, e.ftsIndexing(ctx)); err != nil {
		return false, err
	}
	if err := s.afterPublication(ctx); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.cacheMu.Lock()
	s.cache.upsert(record)
	s.cacheMu.Unlock()
	e.generation(id).Add(1)
	if graphChanged {
		e.graphGeneration(id).Add(1)
	}
	repair.complete = true
	return !exists, nil
}
func equalStringPtr(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func (e *Engine) indexScanBatch(ctx context.Context, id int64, s *indexState, epoch uint64, batch []PreparedNote) (bool, error) {
	unlock, err := s.lockPublication(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err = s.checkActive(); err != nil {
		return false, err
	}
	notes := make([]PreparedNote, 0, len(batch))
	for _, n := range batch {
		if !s.changedSince(n.Row.Path, epoch) {
			notes = append(notes, n)
		}
	}
	if len(notes) == 0 {
		return false, nil
	}
	s.cacheMu.RLock()
	ix := s.cache
	if ix == nil {
		s.cacheMu.RUnlock()
		return true, nil
	}
	if len(notes) == 1 {
		s.cacheMu.RUnlock()
		_, err = e.indexPrepared(ctx, id, s, notes[0], false)
		return false, err
	}
	records := make([]indexRecord, 0, len(notes))
	added, graphChanged := false, false
	for i := range notes {
		n := &notes[i]
		old, exists := ix.records[n.Row.Path]
		for j := range n.Links {
			n.Links[j].DstPath = ix.resolver.Resolve(n.Row.Path, n.Links[j].RawTarget)
		}
		sig := graphSig(*n)
		added = added || !exists
		graphChanged = graphChanged || old.GraphSig == nil || *old.GraphSig != sig
		r := noteRecord(n.Row)
		r.GraphSig = &sig
		records = append(records, r)
	}
	s.cacheMu.RUnlock()
	if added {
		s.linksDirty.Store(true)
	}
	if err = e.store.indexNotes(ctx, id, notes, e.ftsIndexing(ctx)); err != nil {
		e.options.Logger.Debug("vault scan batch failed; retrying per note", "vault", id, "error", err)
		for _, n := range notes {
			if _, err = e.indexPrepared(ctx, id, s, n, false); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	repair := e.repair(id, s)
	defer repair.finish()
	if err = s.afterPublication(ctx); err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	s.cacheMu.Lock()
	for _, r := range records {
		s.cache.upsert(r)
	}
	s.cacheMu.Unlock()
	e.generation(id).Add(1)
	if graphChanged || added {
		e.graphGeneration(id).Add(1)
	}
	repair.complete = true
	return false, nil
}
func (e *Engine) reconcileLinks(ctx context.Context, id int64, s *indexState) error {
	rows, err := e.store.AllLinksFull(ctx, id)
	if err != nil {
		return err
	}
	s.cacheMu.RLock()
	ix := s.cache
	if ix == nil {
		s.cacheMu.RUnlock()
		return core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry"}
	}
	changed := []LinkDestination{}
	for _, row := range rows {
		next := ix.resolver.Resolve(row.Source, row.Raw)
		if !equalStringPtr(next, row.Destination) {
			changed = append(changed, LinkDestination{row.RowID, next})
		}
	}
	s.cacheMu.RUnlock()
	if len(changed) == 0 {
		return nil
	}
	if err = e.store.updateLinkDestinations(ctx, id, changed); err != nil {
		return err
	}
	e.graphGeneration(id).Add(1)
	return nil
}
func (e *Engine) scanInner(ctx context.Context, id int64, root string) error {
	e.ftsReady(ctx)
	s := e.indexState(id)
	if err := s.ensure(ctx, e.store, id); err != nil {
		return err
	}
	unlock, err := s.lockPublication(ctx)
	if err != nil {
		return err
	}
	epoch := s.startScan()
	unlock()
	defer s.finishScan()
	walk, err := walkWithPolicy(root, e.policy())
	if err != nil {
		return dbError("walk", err)
	}
	e.mu.Lock()
	hook := e.scanHook
	e.scanHook = nil
	e.mu.Unlock()
	if hook != nil {
		hook(&walk)
	}
	notes, err := e.store.NoteSigs(ctx, id)
	if err != nil {
		return err
	}
	files, err := e.store.FileSigs(ctx, id)
	if err != nil {
		return err
	}
	changedNotes, removedNotes := Diff(walk.Notes, notes)
	changedFiles, removedFiles := Diff(walk.Files, files)
	legacy, err := e.store.stringRows(ctx, "SELECT path FROM vault_notes WHERE vault_id=? AND size>? AND content_index_status='full'", "", id, int64(MaxFTSBytes))
	if err != nil {
		return err
	}
	present, changed := map[string]bool{}, map[string]bool{}
	for _, n := range walk.Notes {
		present[n.Rel] = true
	}
	for _, p := range changedNotes {
		changed[p] = true
	}
	for _, p := range legacy {
		if present[p] && !changed[p] {
			changedNotes = append(changedNotes, p)
			changed[p] = true
		}
	}
	incomplete := !walk.Complete
	batch := []PreparedNote{}
	batchBytes := 0
	flush := func() error {
		part, err := e.indexScanBatch(ctx, id, s, epoch, batch)
		incomplete = incomplete || part
		batch = nil
		batchBytes = 0
		return err
	}
	for _, rel := range changedNotes {
		if s.changedSince(rel, epoch) {
			continue
		}
		n, err := e.prep.file(ctx, joinPath(root, rel), rel)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var typed core.Error
			if errors.As(err, &typed) && typed.Kind == core.Conflict {
				incomplete = true
			} else {
				e.options.Logger.Warn("vault note skipped by scan", "vault", id, "path", rel, "error", err)
			}
			continue
		}
		batch = append(batch, n)
		batchBytes += len(n.Body)
		if len(batch) >= 200 || batchBytes >= 16*1024*1024 {
			if err = flush(); err != nil {
				return err
			}
		}
	}
	if len(batch) > 0 {
		if err = flush(); err != nil {
			return err
		}
	}
	fileSizes := map[string]WalkEntry{}
	for _, f := range walk.Files {
		fileSizes[f.Rel] = f
	}
	for start := 0; start < len(changedFiles); start += 500 {
		chunk := changedFiles[start:min(start+500, len(changedFiles))]
		unlock, err := s.lockPublication(ctx)
		if err != nil {
			return err
		}
		err = func() error {
			defer unlock()
			if err := s.checkActive(); err != nil {
				return err
			}
			verified := []Signature{}
			for _, rel := range chunk {
				if s.changedSince(rel, epoch) {
					continue
				}
				expected, ok := fileSizes[rel]
				if !ok {
					continue
				}
				current, err := os.Lstat(joinPath(root, rel))
				if err != nil || current.Size() != expected.Size || mtime(current) != expected.MtimeNS {
					incomplete = true
					continue
				}
				verified = append(verified, Signature{rel, expected.Size, expected.MtimeNS})
			}
			if len(verified) == 0 {
				return nil
			}
			s.cacheMu.RLock()
			added := false
			if ix := s.cache; ix != nil {
				for _, f := range verified {
					if _, exists := ix.records[f.Path]; !exists {
						added = true
						break
					}
				}
			}
			s.cacheMu.RUnlock()
			if added {
				s.linksDirty.Store(true)
			}
			repair := e.repair(id, s)
			defer repair.finish()
			if err := e.store.UpsertFilesBatch(ctx, id, verified); err != nil {
				return err
			}
			if err := s.afterPublication(ctx); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			s.cacheMu.Lock()
			if ix := s.cache; ix != nil {
				for _, f := range verified {
					ix.upsert(fileRecord(f.Path))
				}
			} else {
				incomplete = true
			}
			s.cacheMu.Unlock()
			e.generation(id).Add(1)
			repair.complete = true
			return nil
		}()
		if err != nil {
			return err
		}
	}
	if !incomplete {
		policy := e.policy()
		filter := !policy.InProtectedDir(root)
		type removal struct {
			path string
			note bool
		}
		removed := []removal{}
		for _, p := range removedNotes {
			removed = append(removed, removal{p, true})
		}
		for _, p := range removedFiles {
			removed = append(removed, removal{p, false})
		}
		for start := 0; start < len(removed); start += 500 {
			chunk := removed[start:min(start+500, len(removed))]
			unlock, err := s.lockPublication(ctx)
			if err != nil {
				return err
			}
			err = func() error {
				defer unlock()
				if err := s.checkActive(); err != nil {
					return err
				}
				dropNotes, dropFiles := []string{}, []string{}
				for _, r := range chunk {
					if s.changedSince(r.path, epoch) {
						continue
					}
					path := joinPath(root, r.path)
					excluded := filter && (policy.IsDeniedFile(path) || policy.InProtectedDir(path))
					_, err := os.Lstat(path)
					if !excluded && !errors.Is(err, os.ErrNotExist) {
						if err == nil {
							exact, err := ExactRegularFile(root, r.path)
							if err != nil || exact {
								incomplete = true
								continue
							}
						} else {
							incomplete = true
							continue
						}
					}
					if r.note {
						dropNotes = append(dropNotes, r.path)
					} else {
						dropFiles = append(dropFiles, r.path)
					}
				}
				if len(dropNotes) == 0 && len(dropFiles) == 0 {
					return nil
				}
				s.linksDirty.Store(true)
				repair := e.repair(id, s)
				defer repair.finish()
				if err := e.store.RemoveNotesBatch(ctx, id, dropNotes); err != nil {
					return err
				}
				if err := e.store.RemoveFilesBatch(ctx, id, dropFiles); err != nil {
					return err
				}
				if err := s.afterPublication(ctx); err != nil {
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				s.cacheMu.Lock()
				if ix := s.cache; ix != nil {
					for _, p := range append(dropNotes, dropFiles...) {
						ix.remove(p)
					}
				}
				s.cacheMu.Unlock()
				e.generation(id).Add(1)
				if len(dropNotes) > 0 {
					e.graphGeneration(id).Add(1)
				}
				repair.complete = true
				return nil
			}()
			if err != nil {
				return err
			}
		}
	}
	if s.linksDirty.Load() {
		unlock, err := s.lockPublication(ctx)
		if err != nil {
			return err
		}
		err = func() error {
			defer unlock()
			if err := s.checkActive(); err != nil {
				return err
			}
			if err := e.reconcileLinks(ctx, id, s); err != nil {
				return err
			}
			s.linksDirty.Store(false)
			return nil
		}()
		if err != nil {
			return err
		}
	}
	if incomplete {
		return core.Error{Kind: core.Conflict, Detail: "Vault scan incomplete; existing index entries were preserved, retry scan"}
	}
	dirs := map[string]bool{}
	for _, p := range walk.Directories {
		dirs[p] = true
	}
	s.diskDirsMu.Lock()
	same := len(dirs) == len(s.diskDirs)
	if same {
		for p := range dirs {
			if !s.diskDirs[p] {
				same = false
				break
			}
		}
	}
	if !same {
		s.diskDirs = dirs
		e.generation(id).Add(1)
	}
	s.diskDirsMu.Unlock()
	return nil
}
