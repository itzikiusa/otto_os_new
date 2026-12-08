package sessiontranscripthttp

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/transcript"
	"otto/internal/transcript/history"
	"otto/internal/transcript/hostfold"
	"path/filepath"
	"strconv"
	"strings"
)

func (h *handler) confineHistory(raw string) (resolved, error) {
	if !filepath.IsAbs(raw) {
		return resolved{}, core.Error{Kind: core.Invalid, Detail: "transcript_path must be absolute"}
	}
	if h.o.Roots.Isolated && strings.Contains(raw, "/crates/otto-transcript/fixtures/") {
		if canonical, e := canonicalPath(raw); e == nil && isFile(canonical) {
			if p := transcript.ProviderForPath(raw); p != nil {
				return resolved{*p, canonical}, nil
			}
		}
	}
	roots := h.o.Roots.Discover(h.o.Home, h.o.DataDir)
	for _, set := range []struct {
		roots []transcript.Root
		p     transcript.Provider
	}{{roots.Claude, transcript.ProviderClaude}, {roots.Codex, transcript.ProviderCodex}} {
		for _, root := range set.roots {
			canonical, e := canonicalPath(raw)
			if e != nil {
				continue
			}
			base, e := canonicalPath(root.Dir)
			if e == nil && within(canonical, base) && isFile(canonical) && filepath.Ext(canonical) == ".jsonl" {
				return resolved{set.p, canonical}, nil
			}
		}
	}
	return resolved{}, forbidden("transcript_path must be a .jsonl under a Claude projects or Codex sessions root")
}
func notYourTranscript() error {
	return forbidden("this transcript is not one of your sessions; workspace admin required")
}
func (h *handler) historyPathGate(ctx context.Context, a auth.Context, workspace, path string) error {
	if a.EffectiveUser.IsRoot || h.o.Policy.Workspace(ctx, a, workspace, auth.Admin) == nil {
		return nil
	}
	canonical, e := canonicalPath(path)
	if e != nil {
		return notYourTranscript()
	}
	var sid *string
	if p := transcript.ProviderForPath(canonical); p != nil {
		sid = transcript.SessionIDFromName(*p, canonical)
	}
	var one int
	e = h.o.Sessions.Pool().Reader.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE workspace_id=?1 AND created_by=?2 AND (transcript_path IN (?3,?4) OR (?5 IS NOT NULL AND provider_session_id=?5 AND transcript_path IS NULL)) LIMIT 1`, workspace, a.EffectiveUser.ID, canonical, path, sid).Scan(&one)
	if e == nil {
		return nil
	}
	if e != sql.ErrNoRows {
		return core.Error{Kind: core.Internal, Detail: "history gate lookup: " + e.Error()}
	}
	own, e := h.o.Manager.ListByWorkspaceForUser(ctx, workspace, a.EffectiveUser.ID)
	if e != nil {
		return e
	}
	ids := make([]string, 0, len(own))
	for _, s := range own {
		ids = append(ids, s.ID)
	}
	repo := history.NewIndexRepo(h.o.Sessions.Pool())
	missing := repo.FreshMissingMarks(ctx, ids)
	paths, e := h.o.Sessions.TranscriptPathsForWorkspace(ctx, workspace)
	if e != nil {
		return e
	}
	persisted := map[string]*string{}
	for _, p := range paths {
		persisted[p.ID] = p.Path
	}
	for _, s := range own {
		if missing[s.ID] {
			continue
		}
		r, fresh, why := h.resolveSync(s, persisted[s.ID])
		if why != nil {
			continue
		}
		c, e := canonicalPath(r.path)
		if e == nil && c == canonical {
			if fresh {
				repo.RecordFound(ctx, s.ID, r.path)
			}
			return nil
		}
	}
	return notYourTranscript()
}
func (h *handler) historyRead(w http.ResponseWriter, r *http.Request, a auth.Context, workspace, img, action string, q query) {
	if e := h.o.Policy.Workspace(r.Context(), a, workspace, auth.Viewer); e != nil {
		problem(w, r, e)
		return
	}
	resolved, e := h.confineHistory(*q.path)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = h.historyPathGate(r.Context(), a, workspace, resolved.path); e != nil {
		problem(w, r, e)
		return
	}
	if action == "history-image" {
		path, mime, ok := hostfold.ImageStore(h.o.DataDir, resolved.provider, resolved.path).Find(img)
		if !ok {
			problem(w, r, core.Error{Kind: core.NotFound, Detail: "image not found"})
			return
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "read image: " + e.Error()})
			return
		}
		serveBytes(w, r, raw, mime, filepath.Base(path), true)
		return
	}
	var before *uint64
	if q.before != nil && *q.before != "" {
		n, e := strconv.ParseUint(strings.TrimPrefix(*q.before, "+"), 10, 64)
		if e != nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "bad `before` cursor"})
			return
		}
		before = &n
	}
	snap, e := h.fold(r.Context(), resolved, q.sub)
	if e != nil {
		problem(w, r, e)
		return
	}
	if action == "history-artifacts" {
		write(w, r, 200, newestFirst(snap.Folded.Artifacts))
		return
	}
	metas := snap.Subagents
	if before != nil {
		metas = nil
	}
	page := snap.Folded.Page(before, int(q.limit), metas)
	if q.sub != nil {
		page.Title = nil
		page.Stats.CostUSD = nil
		page.Stats.DurationMS = nil
		page.Stats.InputTokens = nil
		page.Stats.OutputTokens = nil
		page.Subagents = []transcript.SubagentMeta{}
	}
	write(w, r, 200, page)
}
