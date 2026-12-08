package sessiontranscripthttp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"otto/internal/transcript/history"
	"path/filepath"
	"strings"
)

type historyCursor struct {
	Version uint8  `json:"version"`
	Scope   string `json:"scope"`
	At      string `json:"at"`
	Key     string `json:"key"`
}
type historyPage struct {
	Entries    []transcript.HistoryEntry `json:"entries"`
	NextCursor *string                   `json:"next_cursor"`
}

func clean(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}
func historyScope(q query, workspace, owner string, admin bool) string {
	raw := transcript.SourceJSON([]any{workspace, owner, admin, clean(q.search), clean(q.provider), clean(q.status), clean(q.cwd)})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func invalidCursor() error {
	return core.Error{Kind: core.Invalid, Detail: "invalid history cursor; reload the list"}
}
func decodeCursor(raw *string, scope string) (*historyCursor, error) {
	if raw == nil {
		return nil, nil
	}
	if len(*raw) > 4096 {
		return nil, invalidCursor()
	}
	for _, c := range *raw {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return nil, invalidCursor()
		}
	}
	b, e := base64.RawURLEncoding.Strict().DecodeString(*raw)
	if e != nil {
		return nil, invalidCursor()
	}
	fields, pe := serdejson.Parse(b, serdejson.Schema{Name: "Cursor", Fields: []serdejson.Field{{Name: "version", Kind: serdejson.Int64, Required: true}, {Name: "scope", Kind: serdejson.String, Required: true}, {Name: "at", Kind: serdejson.String, Required: true}, {Name: "key", Kind: serdejson.String, Required: true}}})
	if pe != nil {
		return nil, invalidCursor()
	}
	var c historyCursor
	if json.Unmarshal(fields["version"], &c.Version) != nil || json.Unmarshal(fields["scope"], &c.Scope) != nil || json.Unmarshal(fields["at"], &c.At) != nil || json.Unmarshal(fields["key"], &c.Key) != nil || c.Version != 1 || c.Scope != scope {
		return nil, invalidCursor()
	}
	return &c, nil
}
func encodeCursor(c historyCursor) *string {
	raw := []byte(`{"version":`)
	raw = append(raw, transcript.SourceJSON(c.Version)...)
	raw = append(raw, []byte(`,"scope":`)...)
	raw = append(raw, transcript.SourceJSON(c.Scope)...)
	raw = append(raw, []byte(`,"at":`)...)
	raw = append(raw, transcript.SourceJSON(c.At)...)
	raw = append(raw, []byte(`,"key":`)...)
	raw = append(raw, transcript.SourceJSON(c.Key)...)
	raw = append(raw, '}')
	s := base64.RawURLEncoding.EncodeToString(raw)
	return &s
}

func historyMatches(q query, e transcript.HistoryEntry) bool {
	if raw := clean(q.provider); raw != nil {
		if p := transcript.ParseProvider(*raw); p != nil && *p != e.Provider {
			return false
		}
	}
	needle := clean(q.search)
	if needle == nil {
		return true
	}
	lower := cases.Lower(language.Und)
	n := lower.String(*needle)
	for _, s := range []*string{e.Title, e.FirstPrompt, &e.CWD} {
		if s != nil && strings.Contains(lower.String(*s), n) {
			return true
		}
	}
	return false
}
func repoName(path string) *string {
	if path == "" {
		return nil
	}
	name := filepath.Base(path)
	if name == "/" || name == "." || name == ".." || name == "" {
		return nil
	}
	return &name
}
func historyResumable(s sessionmodel.Session) bool {
	return s.ProviderSessionID != nil || s.Status == sessionmodel.Reconnectable
}
func (h *handler) historyList(w http.ResponseWriter, r *http.Request, a auth.Context, workspace string, q query, legacy bool) {
	if e := h.o.Policy.Workspace(r.Context(), a, workspace, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	admin := a.EffectiveUser.IsRoot || h.o.Policy.Workspace(r.Context(), a, workspace, auth.Admin) == nil
	scope := historyScope(q, workspace, a.EffectiveUser.ID, admin)
	cursor, e := decodeCursor(q.cursor, scope)
	if e != nil {
		problem(w, r, e)
		return
	}
	if legacy {
		if before := clean(q.before); before != nil {
			cursor = &historyCursor{Version: 1, Scope: scope, At: *before, Key: "\U0010ffff"}
		}
	}
	var before *history.CursorPoint
	if cursor != nil {
		before = &history.CursorPoint{At: cursor.At, Key: cursor.Key}
	}
	repo := history.NewIndexRepo(h.o.Sessions.Pool())
	limit := int(q.limit)
	budget := 4 * limit
	candidates, e := repo.Candidates(r.Context(), history.PageRequest{Workspace: workspace, Owner: a.EffectiveUser.ID, Admin: admin, Status: clean(q.status), CWD: clean(q.cwd), Before: before, Budget: budget})
	if e != nil {
		problem(w, r, e)
		return
	}
	total := len(candidates)
	if len(candidates) > budget {
		candidates = candidates[:budget]
	}
	unpersisted := []string{}
	for _, c := range candidates {
		if c.PersistedPath == nil && c.Session != nil {
			unpersisted = append(unpersisted, c.Session.ID)
		}
	}
	skip := repo.FreshMissingMarks(r.Context(), unpersisted)
	resolvedRows := make([]*resolved, len(candidates))
	missing := []string{}
	paths := []string{}
	for i, c := range candidates {
		if c.Session == nil || skip[c.Session.ID] {
			continue
		}
		rr, fresh, why := h.resolveSync(*c.Session, c.PersistedPath)
		if why == nil {
			resolvedRows[i] = &rr
			paths = append(paths, rr.path)
			if fresh {
				repo.RecordFound(r.Context(), c.Session.ID, rr.path)
			}
		} else if c.PersistedPath == nil && c.Session.Status == sessionmodel.Exited && *why == transcript.TranscriptMissing {
			missing = append(missing, c.Session.ID)
		}
	}
	repo.MarkMissing(r.Context(), missing)
	indexed, e := repo.IndexedPaths(r.Context(), paths)
	if e != nil {
		problem(w, r, e)
		return
	}
	byPath := map[string]history.IndexRow{}
	for _, row := range indexed {
		byPath[row.Path] = row
	}
	page := historyPage{Entries: []transcript.HistoryEntry{}}
	var last *historyCursor
	scanned := 0
	for i, c := range candidates {
		scanned++
		last = &historyCursor{1, scope, c.At, c.Key}
		var entry *transcript.HistoryEntry
		if s, rr := c.Session, resolvedRows[i]; s != nil && rr != nil {
			row := byPath[rr.path]
			title := s.Title
			titleP := &title
			if strings.TrimSpace(title) == "" {
				titleP = row.Title
			}
			var turns *uint64
			if row.Turns != nil {
				n := uint64(max(*row.Turns, 0))
				turns = &n
			}
			entry = &transcript.HistoryEntry{SessionID: &s.ID, Provider: rr.provider, Title: titleP, FirstPrompt: row.FirstPrompt, CWD: s.CWD, RepoName: repoName(s.CWD), StartedAt: s.CreatedAt.RFC3339(), LastActiveAt: c.At, Turns: turns, Status: string(s.Status), TranscriptPath: rr.path, Resumable: historyResumable(*s), Archived: s.Archived}
		} else if row := c.Indexed; row != nil {
			if p := transcript.ParseProvider(row.Provider); p != nil {
				cwd := ""
				if row.CWD != nil {
					cwd = *row.CWD
				}
				started := c.At
				if row.StartedAt != nil {
					started = *row.StartedAt
				}
				var turns *uint64
				if row.Turns != nil {
					n := uint64(max(*row.Turns, 0))
					turns = &n
				}
				entry = &transcript.HistoryEntry{Provider: *p, Title: row.Title, FirstPrompt: row.FirstPrompt, CWD: cwd, RepoName: repoName(cwd), StartedAt: started, LastActiveAt: c.At, Turns: turns, Status: "on_disk", TranscriptPath: row.Path, Resumable: row.ProviderSessionID != nil}
			}
		}
		if entry != nil && historyMatches(q, *entry) {
			page.Entries = append(page.Entries, *entry)
		}
		if len(page.Entries) == limit {
			break
		}
	}
	if scanned < total && last != nil {
		page.NextCursor = encodeCursor(*last)
	}
	if legacy {
		write(w, r, 200, page.Entries)
	} else {
		write(w, r, 200, page)
	}
}
