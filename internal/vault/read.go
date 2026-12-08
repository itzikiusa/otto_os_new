package vault

import (
	"context"
	"otto/internal/core"
	"sort"
	"strings"
)

func checkRel(path string) (string, error) {
	p := strings.TrimSpace(path)
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	if p == "" {
		return "", core.Error{Kind: core.Invalid, Detail: "empty path"}
	}
	if strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") || len(p) > 1024 {
		return "", core.Error{Kind: core.Invalid, Detail: "invalid path: " + path}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." || seg == "" {
			return "", core.Error{Kind: core.Invalid, Detail: "invalid path: " + path}
		}
		if strings.HasPrefix(seg, ".") {
			return "", core.Error{Kind: core.Invalid, Detail: "hidden segments are not allowed: " + path}
		}
	}
	return p, nil
}
func (e *Engine) Dir(ctx context.Context, ws string, id int64, path string) (DirListing, error) {
	done, err := e.admit()
	if err != nil {
		return DirListing{}, err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return DirListing{}, err
	}
	e.EnsureFresh(id)
	rel := ""
	if strings.TrimSpace(path) != "" {
		rel, err = checkRel(path)
		if err != nil {
			return DirListing{}, err
		}
	}
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return DirListing{}, err
	}
	s.cacheMu.RLock()
	if s.cache == nil {
		s.cacheMu.RUnlock()
		return DirListing{}, core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry"}
	}
	entries := s.cache.dir(rel)
	s.cacheMu.RUnlock()
	dirs, err := childDirectories(v.RootPath, rel, e.policy())
	if err != nil {
		return DirListing{}, dbError("list vault directories", err)
	}
	counts := map[string]int64{}
	out := []DirEntry{}
	for _, entry := range entries {
		if entry.Kind == "dir" {
			counts[entry.Path] = entry.Children
		} else {
			out = append(out, entry)
		}
	}
	for _, path := range dirs {
		out = append(out, DirEntry{Name: basename(path), Path: path, Kind: "dir", Children: counts[path]})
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
	return DirListing{Path: rel, Entries: out}, nil
}
func (e *Engine) Tags(ctx context.Context, ws string, id int64) ([]TagCount, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err = e.getScoped(ctx, ws, id); err != nil {
		return nil, err
	}
	e.EnsureFresh(id)
	return e.store.TagCounts(ctx, id)
}
func fuzzyScore(query, candidate string) *float32 {
	q, c := []rune(query), []rune(candidate)
	if len(q) == 0 {
		zero := float32(0)
		return &zero
	}
	score := float32(0)
	qi, last := 0, -2
	for i, ch := range c {
		if qi < len(q) && equalASCIIChar(ch, q[qi]) {
			boundary := i == 0 || strings.ContainsRune(" /-_.", c[i-1])
			bonus := float32(1)
			if boundary {
				bonus += 1.5
			}
			if last == i-1 {
				bonus += 1
			}
			score += bonus
			last = i
			qi++
		}
	}
	if qi < len(q) {
		return nil
	}
	score -= float32(len(c)) * .01
	return &score
}
func equalASCIIChar(a, b rune) bool {
	if a >= 'A' && a <= 'Z' {
		a += 32
	}
	if b >= 'A' && b <= 'Z' {
		b += 32
	}
	return a == b
}
func (e *Engine) Switcher(ctx context.Context, ws string, id int64, q string) ([]SwitchHit, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err = e.getScoped(ctx, ws, id); err != nil {
		return nil, err
	}
	e.EnsureFresh(id)
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return nil, err
	}
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	ix := s.cache
	if ix == nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry"}
	}
	query := sourceLower(strings.TrimSpace(q))
	paths := make([]string, 0, len(ix.records))
	for path := range ix.records {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	out := []SwitchHit{}
	for _, path := range paths {
		r := ix.records[path]
		if r.Kind != "note" || r.Reserved {
			continue
		}
		title := *r.Title
		if query == "" {
			out = append(out, SwitchHit{Path: path, Title: title})
			if len(out) >= 50 {
				break
			}
			continue
		}
		var best *float32
		bestIndex := 0
		for i, cand := range r.SearchLC {
			if score := fuzzyScore(query, cand); score != nil && (best == nil || *score > *best) {
				best = score
				bestIndex = i
			}
		}
		if best != nil {
			var alias *string
			if bestIndex >= 2 && bestIndex-2 < len(r.Aliases) {
				alias = clonePtr(&r.Aliases[bestIndex-2])
			}
			out = append(out, SwitchHit{Path: path, Title: title, Alias: alias, Score: *best})
		}
	}
	if query != "" {
		sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
		if len(out) > 50 {
			out = out[:50]
		}
	}
	return out, nil
}
func ftsExpr(text string) string {
	parts := strings.Fields(text)
	for i, s := range parts {
		parts[i] = `"` + strings.ReplaceAll(s, `"`, "") + `"*`
	}
	return strings.Join(parts, " ")
}
func (e *Engine) Search(ctx context.Context, ws string, id int64, req SearchReq) ([]SearchHit, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err = e.getScoped(ctx, ws, id); err != nil {
		return nil, err
	}
	e.EnsureFresh(id)
	limit := int64(50)
	if req.Limit > 0 && req.Limit <= 200 {
		limit = int64(req.Limit)
	}
	tag, path, typ := clonePtr(req.Tag), clonePtr(req.PathPrefix), clonePtr(req.OKFType)
	terms := []string{}
	for _, tok := range strings.Fields(req.Query) {
		if v, ok := strings.CutPrefix(tok, "tag:"); ok {
			v = strings.TrimLeft(v, "#")
			tag = &v
		} else if v, ok := strings.CutPrefix(tok, "path:"); ok {
			path = &v
		} else if v, ok := strings.CutPrefix(tok, "type:"); ok {
			typ = &v
		} else {
			terms = append(terms, tok)
		}
	}
	if tag != nil {
		v := strings.TrimLeft(*tag, "#")
		tag = optional(v)
	}
	if path != nil {
		v := strings.TrimLeft(*path, "/")
		path = optional(v)
	}
	if typ != nil {
		typ = optional(*typ)
	}
	filters := SearchFilters{Tag: tag, PathPrefix: path, OKFType: typ}
	text := strings.Join(terms, " ")
	if strings.TrimSpace(text) == "" {
		return e.store.searchFiltered(ctx, id, searchMode{kind: searchFilterOnly}, filters, limit)
	}
	if e.ftsReady(ctx) {
		hits, err := e.store.searchFiltered(ctx, id, searchMode{kind: searchFTS, text: ftsExpr(text)}, filters, limit)
		if err == nil && len(hits) > 0 {
			return hits, nil
		}
	}
	return e.store.searchFiltered(ctx, id, searchMode{kind: searchLike, text: text}, filters, limit)
}
