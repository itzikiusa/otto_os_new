package vault

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"unicode/utf8"
)

func (e *Engine) Note(ctx context.Context, ws string, id int64, path string) (NoteFull, error) {
	done, err := e.admit()
	if err != nil {
		return NoteFull{}, err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return NoteFull{}, err
	}
	e.EnsureFresh(id)
	rel, err := checkRel(path)
	if err != nil {
		return NoteFull{}, err
	}
	abs, err := e.absGuarded(v.RootPath, rel)
	if err != nil {
		return NoteFull{}, err
	}
	if _, err = os.Stat(abs); err != nil {
		return NoteFull{}, core.Error{Kind: core.NotFound, Detail: "note " + rel}
	}
	parent, name, err := textParent(v.RootPath, rel)
	if err != nil {
		return NoteFull{}, err
	}
	defer closeFD(parent)
	raw, err := textFileBytes(ctx, parent, name)
	if err != nil {
		return NoteFull{}, err
	}
	if raw == nil {
		return NoteFull{}, core.Error{Kind: core.NotFound, Detail: "note " + rel}
	}
	if !utf8.Valid(raw) {
		return NoteFull{}, core.Error{Kind: core.Invalid, Detail: "note is not UTF-8"}
	}
	prepared, err := e.prepareNoteRead(ctx, rel, raw)
	if err != nil {
		return NoteFull{}, err
	}
	s := e.indexState(id)
	if err = s.ensure(ctx, e.store, id); err != nil {
		return NoteFull{}, err
	}
	s.cacheMu.RLock()
	ix := s.cache
	if ix == nil {
		s.cacheMu.RUnlock()
		return NoteFull{}, core.Error{Kind: core.Conflict, Detail: "Vault index is refreshing; retry"}
	}
	resolver := ix.resolver
	if _, exists := ix.records[rel]; !exists {
		resolver = resolver.Clone()
		resolver.Insert(rel)
	}
	for i := range prepared.Links {
		prepared.Links[i].DstPath = resolver.Resolve(rel, prepared.Links[i].RawTarget)
	}
	s.cacheMu.RUnlock()
	return NoteFull{Meta: prepared.Meta(), Raw: string(raw), Outgoing: prepared.Links}, nil
}
func (e *Engine) AssetPath(ctx context.Context, ws string, id int64, path string) (string, error) {
	done, err := e.admit()
	if err != nil {
		return "", err
	}
	defer done()
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return "", err
	}
	rel, err := checkRel(path)
	if err != nil {
		return "", err
	}
	p, err := e.absConfined(v.RootPath, rel)
	if err != nil {
		var ce core.Error
		if errors.As(err, &ce) && ce.Kind == core.NotFound {
			return "", core.Error{Kind: core.NotFound, Detail: "asset " + rel}
		}
		return "", err
	}
	if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
		return "", core.Error{Kind: core.NotFound, Detail: "asset " + rel}
	}
	return p, nil
}
