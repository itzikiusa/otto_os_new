package reporules

import (
	"context"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
)

// RenderContextBlock is the source finding_context renderer. User-authored
// extra_context_md remains separate from this machine-managed enabled-rule block.
func RenderContextBlock(rules []findingmodel.RepoRule) string {
	var out strings.Builder
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		out.WriteString("- **" + strings.TrimSpace(r.Title) + "**")
		tags := []string{}
		for _, v := range []*string{r.Category, r.Severity} {
			if v != nil && strings.TrimSpace(*v) != "" {
				tags = append(tags, strings.TrimSpace(*v))
			}
		}
		if r.Glob != nil && strings.TrimSpace(*r.Glob) != "" {
			tags = append(tags, "scope: "+strings.TrimSpace(*r.Glob))
		}
		if len(tags) > 0 {
			out.WriteString(" _(" + strings.Join(tags, ", ") + ")_")
		}
		out.WriteByte('\n')
		body := strings.TrimSpace(r.Body)
		if body != "" {
			for _, line := range strings.Split(body, "\n") {
				out.WriteString("  " + strings.TrimSuffix(line, "\r") + "\n")
			}
		}
	}
	return strings.TrimRight(out.String(), " \t\n\r\v\f\u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000")
}

func (r *Repository) ApplyToContext(ctx context.Context, workspaces *workspaces.Repo, id string) error {
	if r == nil || !workspaces.UsesStore(r.store) {
		return core.Error{Kind: core.Internal, Detail: "repo rules require the same selected workspace store"}
	}
	rules, e := r.ListEnabled(ctx, id)
	if e != nil {
		return e
	}
	return workspaces.UpdateRepoRules(ctx, id, RenderContextBlock(rules))
}

func (r *Repository) UsesStore(store *state.Store) bool { return r != nil && r.store == store }
