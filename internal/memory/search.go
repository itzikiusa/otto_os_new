package memory

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
)

func (s *Service) Search(ctx context.Context, ws string, q MemoryQuery) ([]MemoryHit, error) {
	limit := 20
	if q.K > 0 {
		limit = int(min(q.K, 200))
	}
	if s.remote != nil {
		q.K = uint64(limit)
		return s.remote.Search(ctx, ws, q)
	}
	text := ""
	if q.Text != nil {
		text = *q.Text
	}
	f := searchFilter{q.Collection, q.StoryID, q.Viewer, q.Kinds, q.IncludeInactive, limit * 4}
	var rows []Memory
	var err error
	if strings.TrimSpace(text) != "" && s.WarmFTS(ctx) {
		rows, err = s.searchFTS(ctx, ws, text, f)
		if err != nil {
			return nil, err
		}
	}
	if len(rows) == 0 {
		rows, err = s.searchKeyword(ctx, ws, text, f)
		if err != nil {
			return nil, err
		}
	}
	hits := []MemoryHit{}
	for i, m := range rows {
		base := float32(1) / (1 + float32(i))
		if (!q.IncludeInactive && !m.Active) || (q.Viewer != nil && m.Visibility != "shared" && m.CreatedBy != *q.Viewer) || (q.StoryID != nil && (m.StoryID == nil || *m.StoryID != *q.StoryID)) || (q.Collection != nil && m.Collection != *q.Collection) || (len(q.Kinds) > 0 && !contains(q.Kinds, m.Kind)) {
			continue
		}
		scope := q.StoryID != nil && m.StoryID != nil && *q.StoryID == *m.StoryID
		// Source supplies recency_days=0, so its powf recency term is exactly 1.
		usage := float32(math.Log(float64(float32(1) + float32(m.AccessCount))))
		score := base * (float32(1) + float32(.3) + float32(.05)*usage + float32(.2)*(m.Confidence*m.Salience))
		if scope {
			score += .15
		}
		reasons := []ContextReason{}
		if strings.TrimSpace(text) != "" {
			reasons = append(reasons, ContextReason{"keyword", fmt.Sprintf("matched \"%s\"", strings.TrimSpace(text)), 1})
		}
		if scope {
			reasons = append(reasons, ContextReason{"scope", "same story", .15})
		}
		if len(reasons) == 0 {
			reasons = append(reasons, ContextReason{"keyword", "ranked by relevance", base})
		}
		why := make([]string, len(reasons))
		for j, r := range reasons {
			why[j] = r.Detail
		}
		hits = append(hits, MemoryHit{Memory: m, Score: score, Why: why, Reasons: reasons})
		if len(hits) >= limit*3 {
			break
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	hits = hits[:min(len(hits), limit)]
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.Memory.ID
	}
	s.enqueueAccess(ws, ids)
	return hits, nil
}
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func (s *Service) RecallBrief(ctx context.Context, ws, story string, opts RecallOpts) (RecallBrief, error) {
	if s.remote != nil {
		return s.remote.RecallBrief(ctx, ws, story, opts)
	}
	groups := []struct {
		heading string
		kinds   []string
	}{{"Constraints & Requirements", []string{"constraint", "requirement"}}, {"Decisions", []string{"decision"}}, {"Key Facts", []string{"fact"}}, {"Answered Questions", []string{"qa"}}, {"Learnings", []string{"learning"}}, {"Background", []string{"summary", "snapshot"}}}
	total := opts.TokenBudget
	if total == 0 {
		total = 2000
	}
	budget := total
	out := RecallBrief{StoryID: story, Sections: []BriefSection{}, Used: []string{}}
	for _, g := range groups {
		hits, err := s.Search(ctx, ws, MemoryQuery{Text: opts.Focus, StoryID: &story, Kinds: g.kinds, K: 8, Mode: Keyword, Viewer: opts.Viewer})
		if err != nil {
			return RecallBrief{}, err
		}
		var body strings.Builder
		refs := []MemoryRef{}
		for _, h := range hits {
			cost := uint64(len(strings.Fields(h.Memory.Body)))*4/3 + 1
			if cost > budget {
				continue
			}
			budget -= cost
			body.WriteString("- ")
			body.WriteString(strings.NewReplacer("`", "ʼ", "\n", " ").Replace(h.Memory.Body))
			body.WriteByte('\n')
			refs = append(refs, h.Memory.Refs...)
			out.Used = append(out.Used, h.Memory.ID)
		}
		if body.Len() > 0 {
			out.Sections = append(out.Sections, BriefSection{g.heading, body.String(), refs})
		}
	}
	out.TokenEstimate = total - budget
	return out, nil
}
