package mcphttp

import (
	"context"
	"otto/internal/auth"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/profiles"
	"otto/internal/mcprepo"
	"strings"
)

type profiledTools struct {
	inner  outward.OutwardTools
	filter *profiles.Filter
}

func (p profiledTools) List(ctx context.Context, a auth.Context) []any {
	v := p.inner.List(ctx, a)
	if p.filter != nil {
		v = p.filter.RetainListed(v)
	}
	return v
}
func (p profiledTools) Call(ctx context.Context, a auth.Context, tool string, args any) (any, error) {
	if p.filter != nil && !p.filter.Allows(tool) {
		return nil, forbidden(p.filter.Denial(tool))
	}
	return p.inner.Call(ctx, a, tool, args)
}
func (h *Handler) resolveProfile(ctx context.Context, raw *string) (*profiles.Filter, error) {
	return h.resolveProfileFilter(ctx, raw, false)
}

func (h *Handler) resolveProfileFilter(ctx context.Context, raw *string, strict bool) (*profiles.Filter, error) {
	if raw == nil {
		return nil, nil
	}
	repo := mcprepo.NewProfiles(h.options.Store)
	resolve := repo.Resolve
	if strict {
		resolve = repo.ResolveStrict
	}
	rows, err := resolve(ctx, profiles.ParseIDs(*raw))
	if err != nil {
		return nil, err
	}
	defs := make([]profiles.Definition, 0, len(rows))
	for _, r := range rows {
		defs = append(defs, profiles.Definition{ID: r.ID, Name: r.Name, AllTools: r.AllTools, Groups: r.Groups, IncludeTools: r.IncludeTools, ExcludeTools: r.ExcludeTools})
	}
	filter := profiles.NewFilter(defs)
	return &filter, nil
}

func (h *Handler) enforceInvokeProfile(ctx context.Context, query map[string]string, body *string, tool string) error {
	requested, present := query["profile"]
	if !present {
		requested, present = query["profiles"]
	}
	raw := body
	if present {
		if body != nil && strings.TrimSpace(requested) != strings.TrimSpace(*body) {
			return invalid("conflicting profile parameters")
		}
		raw = &requested
	}
	filter, err := h.resolveProfileFilter(ctx, raw, true)
	if err != nil {
		return err
	}
	if filter != nil && !filter.Allows(tool) {
		return forbidden(filter.Denial(tool))
	}
	return nil
}
