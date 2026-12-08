package vault

import (
	"context"
	"database/sql"
	"otto/internal/core"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

type indexRecord struct {
	Path     string
	Title    *string
	Kind     string
	OKFType  *string
	Reserved bool
	Aliases  []string
	GraphSig *uint64
	SearchLC []string
}

func clonePtr[T any](v *T) *T {
	if v == nil {
		return nil
	}
	copy := *v
	return &copy
}
func (r indexRecord) withSearch() indexRecord {
	title := ""
	if r.Title != nil {
		title = *r.Title
	}
	r.SearchLC = []string{sourceLower(title), sourceLower(r.Path)}
	for _, a := range r.Aliases {
		r.SearchLC = append(r.SearchLC, sourceLower(a))
	}
	return r
}
func noteRecord(row NoteRow) indexRecord {
	return (indexRecord{Path: row.Path, Title: clonePtr(&row.Title), Kind: "note", OKFType: clonePtr(row.OKFType), Reserved: row.Reserved, Aliases: stringsJSON(row.AliasesJSON)}).withSearch()
}
func fileRecord(path string) indexRecord {
	return indexRecord{Path: path, Kind: "file", Aliases: []string{}, SearchLC: []string{}}
}
func (r indexRecord) entry() DirEntry {
	return DirEntry{Name: basename(r.Path), Path: r.Path, Kind: r.Kind, Title: clonePtr(r.Title), OKFType: clonePtr(r.OKFType), Reserved: r.Reserved}
}

type vaultIndexes struct {
	records     map[string]indexRecord
	resolver    *ResolveIndex
	directories map[string]map[string]DirEntry
}

func newVaultIndexes() *vaultIndexes {
	return &vaultIndexes{map[string]indexRecord{}, NewResolveIndex(nil), map[string]map[string]DirEntry{}}
}
func parentDir(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}
func (ix *vaultIndexes) directory(path string) map[string]DirEntry {
	if m := ix.directories[path]; m != nil {
		return m
	}
	m := map[string]DirEntry{}
	ix.directories[path] = m
	return m
}
func (ix *vaultIndexes) upsert(r indexRecord) {
	_, exists := ix.records[r.Path]
	ix.directory(parentDir(r.Path))[r.Path] = r.entry()
	if !exists {
		ix.resolver.Insert(r.Path)
		for i := 0; i < len(r.Path); i++ {
			if r.Path[i] != '/' {
				continue
			}
			path := r.Path[:i]
			parent := parentDir(path)
			entries := ix.directory(parent)
			entry, exists := entries[path]
			if !exists {
				entry = DirEntry{Path: path, Name: basename(path), Kind: "dir"}
			}
			entry.Children++
			entries[path] = entry
		}
	}
	r.Title = clonePtr(r.Title)
	r.OKFType = clonePtr(r.OKFType)
	r.GraphSig = clonePtr(r.GraphSig)
	r.Aliases = append([]string(nil), r.Aliases...)
	r.SearchLC = append([]string(nil), r.SearchLC...)
	ix.records[r.Path] = r
}
func (ix *vaultIndexes) remove(path string) {
	if _, ok := ix.records[path]; !ok {
		return
	}
	delete(ix.records, path)
	ix.resolver.Remove(path)
	delete(ix.directories[parentDir(path)], path)
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] != '/' {
			continue
		}
		prefix := path[:i]
		entries := ix.directories[parentDir(prefix)]
		entry, ok := entries[prefix]
		if !ok {
			continue
		}
		entry.Children--
		if entry.Children == 0 {
			delete(entries, prefix)
			delete(ix.directories, prefix)
		} else {
			entries[prefix] = entry
		}
	}
}
func (ix *vaultIndexes) dir(path string) []DirEntry {
	entries := ix.directories[path]
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]DirEntry, 0, len(entries))
	for _, key := range keys {
		entry := entries[key]
		entry.Title = clonePtr(entry.Title)
		entry.OKFType = clonePtr(entry.OKFType)
		out = append(out, entry)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Kind == "dir") != (b.Kind == "dir") {
			return a.Kind == "dir"
		}
		if a.Reserved != b.Reserved {
			return a.Reserved
		}
		return sourceLower(a.Name) < sourceLower(b.Name)
	})
	return out
}

type indexState struct {
	publication chan struct{}
	// Source test timing boundaries; nil for normal operation.
	hookMu              sync.Mutex
	hydrationHook       func()
	publicationHook     func(context.Context) error
	cacheMu             sync.RWMutex
	cache               *vaultIndexes
	epoch               atomic.Uint64
	retired, linksDirty atomic.Bool
	diskDirsMu          sync.Mutex
	diskDirs            map[string]bool
	fenceMu             sync.Mutex
	scanActive          bool
	paths               map[string]uint64
}

func newIndexState() *indexState {
	return &indexState{publication: make(chan struct{}, 1), diskDirs: map[string]bool{}, paths: map[string]uint64{}}
}
func (s *indexState) lockPublication(ctx context.Context) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	select {
	case s.publication <- struct{}{}:
		return func() { <-s.publication }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *indexState) checkActive() error {
	if s.retired.Load() {
		return core.Error{Kind: core.Conflict, Detail: "Vault was unregistered"}
	}
	return nil
}
func (s *indexState) ensure(ctx context.Context, store *Store, id int64) error {
	if e := s.checkActive(); e != nil {
		return e
	}
	s.cacheMu.RLock()
	warm := s.cache != nil
	s.cacheMu.RUnlock()
	if warm {
		return nil
	}
	unlock, e := s.lockPublication(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	if e = s.checkActive(); e != nil {
		return e
	}
	s.cacheMu.RLock()
	warm = s.cache != nil
	s.cacheMu.RUnlock()
	if warm {
		return nil
	}
	if _, e = store.GetVault(ctx, id); e != nil {
		return e
	}
	tx, e := store.pool.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return dbError("Vault index", e)
	}
	defer tx.Rollback()
	rows, e := tx.QueryContext(ctx, "SELECT path,title,okf_type,reserved,aliases_json FROM vault_notes WHERE vault_id=? ORDER BY path", id)
	if e != nil {
		return dbError("Vault index", e)
	}
	records := []indexRecord{}
	for rows.Next() {
		var r indexRecord
		var title, aliases string
		var reserved int64
		if e = rows.Scan(&r.Path, &title, &r.OKFType, &reserved, &aliases); e != nil {
			rows.Close()
			return dbError("Vault index", e)
		}
		r.Title = &title
		r.Kind = "note"
		r.Reserved = reserved != 0
		r.Aliases = stringsJSON(aliases)
		records = append(records, r.withSearch())
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return dbError("Vault index", e)
	}
	files, e := tx.QueryContext(ctx, "SELECT path FROM vault_files WHERE vault_id=? ORDER BY path", id)
	if e != nil {
		return dbError("Vault index", e)
	}
	for files.Next() {
		var path string
		if e = files.Scan(&path); e != nil {
			files.Close()
			return dbError("Vault index", e)
		}
		records = append(records, fileRecord(path))
	}
	e = files.Err()
	files.Close()
	if e != nil {
		return dbError("Vault index", e)
	}
	if e = tx.Commit(); e != nil {
		return dbError("Vault index", e)
	}
	s.hookMu.Lock()
	hook := s.hydrationHook
	s.hydrationHook = nil
	s.hookMu.Unlock()
	if hook != nil {
		hook()
	}
	cache := newVaultIndexes()
	for _, r := range records {
		if e = ctx.Err(); e != nil {
			return e
		}
		cache.upsert(r)
	}
	s.linksDirty.Store(true)
	s.cacheMu.Lock()
	s.cache = cache
	s.cacheMu.Unlock()
	return nil
}
func (s *indexState) startScan() uint64 {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	s.scanActive = true
	s.paths = map[string]uint64{}
	return s.epoch.Load()
}
func (s *indexState) finishScan() {
	s.fenceMu.Lock()
	s.scanActive = false
	s.paths = map[string]uint64{}
	s.fenceMu.Unlock()
}
func (s *indexState) mutated(paths []string) {
	epoch := s.epoch.Add(1)
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	if s.scanActive {
		for _, path := range paths {
			s.paths[path] = epoch
		}
	}
}
func (s *indexState) changedSince(path string, epoch uint64) bool {
	s.fenceMu.Lock()
	defer s.fenceMu.Unlock()
	for prefix, version := range s.paths {
		if version > epoch && (path == prefix || strings.HasPrefix(path, prefix+"/")) {
			return true
		}
	}
	return false
}
func (s *indexState) retire()     { s.retired.Store(true); s.invalidate() }
func (s *indexState) invalidate() { s.cacheMu.Lock(); s.cache = nil; s.cacheMu.Unlock() }

func (s *indexState) afterPublication(ctx context.Context) error {
	s.hookMu.Lock()
	hook := s.publicationHook
	s.publicationHook = nil
	s.hookMu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	return nil
}
