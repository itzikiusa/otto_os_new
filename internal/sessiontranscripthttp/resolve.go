package sessiontranscripthttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnested"
	"otto/internal/transcript"
	"otto/internal/transcript/filecache"
	"otto/internal/transcript/hostfold"
	"otto/internal/usage/pricing"
	"strings"
)

type resolved struct {
	provider transcript.Provider
	path     string
}

func metadata(s sessionmodel.Session) map[string]any {
	var m map[string]any
	json.Unmarshal(s.Meta, &m)
	return m
}
func effectiveProvider(s sessionmodel.Session) string { return sessionnested.EffectiveProvider(s) }

func isFile(p string) bool                                                { m, e := os.Stat(p); return e == nil && m.Mode().IsRegular() }
func reason(v transcript.UnavailableReason) *transcript.UnavailableReason { return &v }
func (h *handler) resolveSync(s sessionmodel.Session, persisted *string) (resolved, bool, *transcript.UnavailableReason) {
	found, fresh, why := h.resolver.ResolveSync(s, persisted)
	return resolved{found.Provider, found.Path}, fresh, why
}
func (h *handler) resolve(ctx context.Context, s sessionmodel.Session) (resolved, *transcript.UnavailableReason) {
	found, why := h.resolver.Resolve(ctx, s)
	return resolved{found.Provider, found.Path}, why
}

func (h *handler) fold(ctx context.Context, r resolved, sub *string) (*filecache.Snapshot, error) {
	k := filecache.Key{Root: h.o.DataDir, Path: r.path, Provider: r.provider}
	if sub != nil {
		if transcript.SubagentPath(r.path, *sub) == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "bad subagent id"}
		}
		k.Sub = *sub
	}
	return h.o.Cache.Get(ctx, k, func() (*filecache.Snapshot, error) {
		metas := []transcript.SubagentMeta{}
		if sub == nil && r.provider == transcript.ProviderClaude {
			var e error
			metas, e = transcript.ReadSubagentsLimited(r.path)
			if e != nil {
				kind := core.Internal
				detail := "read subagent metadata: " + e.Error()
				if strings.HasPrefix(e.Error(), "transcript resource limit") {
					kind = core.PayloadTooLarge
					detail = e.Error()
				}
				return nil, core.Error{Kind: kind, Detail: detail}
			}
		}
		target := r.path
		if sub != nil {
			target = *transcript.SubagentPath(r.path, *sub)
			if !isFile(target) {
				return nil, core.Error{Kind: core.NotFound, Detail: "subagent transcript not found"}
			}
		}
		folded, e := transcript.FoldFileLimited(r.provider, target, transcript.FoldOpts{Images: hostfold.ImageStore(h.o.DataDir, r.provider, r.path), Price: pricing.EstimateCost, Subagents: metas}, transcript.DefaultFoldReadLimits())
		if e != nil {
			kind := core.Internal
			detail := "read transcript: " + e.Error()
			if strings.HasPrefix(e.Error(), "transcript resource limit") {
				kind = core.PayloadTooLarge
				detail = e.Error()
			}
			return nil, core.Error{Kind: kind, Detail: detail}
		}
		return &filecache.Snapshot{Folded: folded, Subagents: metas}, nil
	})
}
