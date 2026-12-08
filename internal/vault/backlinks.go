package vault

import (
	"context"
	"io"
	"os"
	"otto/internal/textutil"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func decimal(n int64) string { return strconv.FormatInt(n, 10) }

type backlinkKey struct {
	id             int64
	source, target string
}
type backlinkContextEntry struct {
	hash, context string
	touched       time.Time
}

const (
	backlinksDefaultLimit = 100
	backlinksMaxLimit     = 200
)

func (e *Engine) Backlinks(ctx context.Context, ws string, id int64, path string) ([]Backlink, error) {
	page, err := e.BacklinksPage(ctx, ws, id, path, 0, 0)
	return page.Backlinks, err
}

func (e *Engine) BacklinksPage(ctx context.Context, ws string, id int64, path string, offset, limit uint64) (BacklinkPage, error) {
	done, err := e.admit()
	if err != nil {
		return BacklinkPage{}, err
	}
	defer done()
	root, rel, err := e.backlinkTarget(ctx, ws, id, path)
	if err != nil {
		return BacklinkPage{}, err
	}
	if limit == 0 {
		limit = backlinksDefaultLimit
	}
	limit = min(limit, backlinksMaxLimit)
	rows, total, err := e.store.backlinksHashedPage(ctx, id, rel, offset, limit)
	if err != nil {
		return BacklinkPage{}, err
	}
	return BacklinkPage{
		Backlinks: e.backlinkRows(root, id, rel, rows, 0, uint64(len(rows))),
		Total:     total, Offset: offset, Limit: limit,
	}, nil
}

func (e *Engine) BacklinksContextWindow(ctx context.Context, ws string, id int64, path string, offset, limit uint64) ([]Backlink, error) {
	done, err := e.admit()
	if err != nil {
		return nil, err
	}
	defer done()
	root, rel, err := e.backlinkTarget(ctx, ws, id, path)
	if err != nil {
		return nil, err
	}
	rows, err := e.store.BacklinksHashed(ctx, id, rel)
	if err != nil {
		return nil, err
	}
	return e.backlinkRows(root, id, rel, rows, offset, min(limit, backlinksDefaultLimit)), nil
}

func (e *Engine) backlinkTarget(ctx context.Context, ws string, id int64, path string) (root, rel string, err error) {
	v, err := e.getScoped(ctx, ws, id)
	if err != nil {
		return "", "", err
	}
	e.EnsureFresh(id)
	rel, err = checkRel(path)
	return v.RootPath, rel, err
}

func (e *Engine) backlinkRows(root string, id int64, rel string, rows []BacklinkHash, offset, limit uint64) []Backlink {
	stem := sourceLower(strings.TrimSuffix(basename(rel), ".md"))
	lower := sourceLower(rel)
	out := make([]Backlink, 0, len(rows))
	for i, row := range rows {
		entry := Backlink{Path: row.Path, Title: row.Title, Kind: row.Kind}
		if uint64(i) < offset || uint64(i)-offset >= limit {
			out = append(out, entry)
			continue
		}
		key := backlinkKey{id, row.Path, rel}
		e.mu.Lock()
		cached, ok := e.backlinkContext[key]
		ok = ok && row.Hash != "" && cached.hash == row.Hash
		if ok {
			cached.touched = time.Now()
			e.backlinkContext[key] = cached
		}
		e.mu.Unlock()
		if ok {
			entry.Context = cached.context
			out = append(out, entry)
			continue
		}
		contextLine := ""
		if abs, err := e.absConfined(root, row.Path); err == nil {
			if f, err := os.Open(abs); err == nil {
				raw, err := io.ReadAll(io.LimitReader(f, MaxFTSBytes))
				f.Close()
				if err == nil && utf8.Valid(raw) {
					contextLine = backlinkContext(string(raw), stem, lower)
				}
			}
		}
		e.mu.Lock()
		if e.backlinkContext == nil {
			e.backlinkContext = map[backlinkKey]backlinkContextEntry{}
		}
		if len(e.backlinkContext) >= 20000 {
			type old struct {
				key backlinkKey
				at  time.Time
			}
			oldest := make([]old, 0, len(e.backlinkContext))
			for k, v := range e.backlinkContext {
				oldest = append(oldest, old{k, v.touched})
			}
			sort.Slice(oldest, func(i, j int) bool { return oldest[i].at.Before(oldest[j].at) })
			for _, old := range oldest[:min(1000, len(oldest))] {
				delete(e.backlinkContext, old.key)
			}
		}
		e.backlinkContext[key] = backlinkContextEntry{row.Hash, contextLine, time.Now()}
		e.mu.Unlock()
		entry.Context = contextLine
		out = append(out, entry)
	}
	return out
}
func backlinkContext(content, stem, rel string) string {
	for _, line := range strings.Split(content, "\n") {
		lower := sourceLower(line)
		if strings.Contains(lower, stem) || strings.Contains(lower, rel) {
			return textutil.PrefixChars(strings.TrimSpace(line), 240)
		}
	}
	return ""
}
