package designassist

import (
	"context"
	"fmt"
	"otto/internal/designhall"
	"otto/internal/improve"
	"otto/internal/memory"
	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/textutil"
	"strings"
)

// completeContext borrows the real source services. Optional contextual reads
// degrade independently; no provider, model, rule application or memory write
// is substituted for a missing read. Runtime construction validates identities.
func completeContext(ctx context.Context, s *designhall.Service, product *productrepo.Repository, engine *improve.Engine, memories *memory.Service, g graphContext) (Assembled, error) {
	out := g.Assembled
	a := g.artifact
	ids, _ := s.Store().StoryIDsFor(ctx, a.ID)
	for _, id := range ids {
		story, e := product.GetStory(ctx, id)
		if e != nil || !g.view.can(ctx, story.WorkspaceID) {
			continue
		}
		body := ""
		if v, e := product.LatestSourceVersion(ctx, story.ID); e == nil && v != nil {
			body = textutil.ClipChars(strings.TrimSpace(v.BodyMD), 2500)
		}
		out.Brief.Story = &StoryBrief{Label: story.SourceKey + " " + story.Title, Excerpt: body}
		break
	}
	var brand *designhall.DesignArtifact
	if a.ProjectID != nil {
		if p, e := s.Store().GetProject(ctx, *a.ProjectID); e == nil && p != nil && p.BrandKitID != nil {
			brand, _ = s.Store().GetArtifact(ctx, *p.BrandKitID)
		}
	}
	if brand == nil {
		for _, l := range g.linksOut {
			if l.Rel == "uses_tokens" && l.DstKind == "artifact" && !l.Broken {
				if b, ok := g.others[l.DstID]; ok {
					brand = &b
				}
				break
			}
		}
	}
	if brand != nil && g.view.can(ctx, brand.WorkspaceID) {
		if v, e := offeredVersion(ctx, s, *brand, nil, nil); e == nil && v != nil {
			tokens := referenceExcerpt(ctx, s, *brand, *v)
			line := fmt.Sprintf("\"%s\" v%d (otto://design/%s@v%d):\n%s", textutil.ClipChars(brand.Title, 120), v.Seq, brand.ID, v.Seq, textutil.ClipChars(tokens, 3000))
			out.Brief.Brand = &line
			out.Brand, _ = orderedjson.Marshal(fields("artifact_id", brand.ID, "version_id", v.ID, "seq", v.Seq))
		}
	}
	rules, _ := engine.DesignRulesActive(ctx, a.WorkspaceID)
	if rules == nil {
		rules = [][2]string{}
	}
	out.Rules = rules
	out.Brief.Rules = append([][2]string{}, rules...)
	terms := append(PromptTerms(g.prompt, 3), PromptTerms(a.Title, 2)...)
	text := strings.Join(terms, " ")
	var q *string
	if text != "" {
		q = &text
	}
	lines := []string{}
	for _, query := range []*string{q, nil} {
		hits, _ := memories.Search(ctx, a.WorkspaceID, memory.MemoryQuery{Text: query, Collection: ptr("design"), K: MaxMemories, Mode: memory.Keyword, Viewer: ptr(g.view.user.ID)})
		for _, hit := range hits {
			m := hit.Memory
			line := m.Body
			if strings.TrimSpace(m.Title) != "" {
				line = strings.TrimSpace(m.Title) + ": " + strings.TrimSpace(m.Body)
			}
			line = strings.ReplaceAll(line, "\n", " ")
			duplicate := false
			for _, old := range lines {
				if old == line {
					duplicate = true
					break
				}
			}
			if !duplicate && len(lines) < MaxMemories {
				lines = append(lines, line)
			}
		}
		if len(lines) > 0 {
			break
		}
	}
	out.Brief.Memories = lines
	return out, nil
}
