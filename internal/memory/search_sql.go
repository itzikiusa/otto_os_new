package memory

import (
	"context"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type searchFilter struct {
	collection, story, viewer *string
	kinds                     []string
	inactive                  bool
	limit                     int
}
type keywordRow struct {
	memory Memory
	score  float32
}

func queryTerms(query string) []string {
	terms := strings.FieldsFunc(cases.Lower(language.Und).String(query), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.Is(unicode.Properties["Other_Alphabetic"], r)
	})
	out := []string{}
	for _, t := range terms {
		if len(t) >= 2 {
			out = append(out, t)
		}
	}
	return out
}
func appendSearchFilter(sql string, args []any, f searchFilter, prefix string) (string, []any) {
	if !f.inactive {
		sql += " AND " + prefix + "active=1"
	}
	if f.collection != nil {
		sql += " AND " + prefix + "collection=?"
		args = append(args, *f.collection)
	}
	if f.story != nil {
		sql += " AND " + prefix + "story_id=?"
		args = append(args, *f.story)
	}
	if len(f.kinds) > 0 {
		sql += " AND " + prefix + "kind IN (" + strings.TrimSuffix(strings.Repeat("?,", len(f.kinds)), ",") + ")"
		for _, k := range f.kinds {
			args = append(args, k)
		}
	}
	if f.viewer != nil {
		sql += " AND (" + prefix + "visibility='shared' OR " + prefix + "created_by=?)"
		args = append(args, *f.viewer)
	}
	return sql, args
}
func (s *Service) searchKeyword(ctx context.Context, ws, query string, f searchFilter) ([]Memory, error) {
	terms := queryTerms(query)
	sql, args := appendSearchFilter("SELECT "+memoryColumns+" FROM memories WHERE workspace_id=?", []any{ws}, f, "")
	if len(terms) > 0 {
		sql += " AND (" + strings.TrimSuffix(strings.Repeat("lower(title || ' ' || body) LIKE ? OR ", len(terms)), " OR ") + ")"
		for _, term := range terms {
			args = append(args, "%"+term+"%")
		}
		sql += " LIMIT ?"
		args = append(args, min(max(f.limit*10, 100), 1000))
	} else {
		sql += " ORDER BY updated_at DESC LIMIT ?"
		args = append(args, f.limit)
	}
	rows, err := s.store.Reader.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, dbError("memory.search_keyword", err)
	}
	defer rows.Close()
	scored := []keywordRow{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			continue
		}
		hay := cases.Lower(language.Und).String(m.Title + " " + m.Body)
		var count float32
		for _, term := range terms {
			if strings.Contains(hay, term) {
				count++
			}
		}
		scored = append(scored, keywordRow{m, count})
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("memory.search_keyword", err)
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })
	out := make([]Memory, 0, min(len(scored), f.limit))
	for _, r := range scored[:min(len(scored), f.limit)] {
		out = append(out, r.memory)
	}
	return out, nil
}
func (s *Service) searchFTS(ctx context.Context, ws, query string, f searchFilter) ([]Memory, error) {
	terms := queryTerms(query)
	if len(terms) == 0 {
		return []Memory{}, nil
	}
	quoted := make([]string, len(terms))
	for i, t := range terms {
		quoted[i] = `"` + t + `"`
	}
	// Explicit qualified columns avoid rowid/rank/map ambiguity in the JOIN.
	columns := "m." + strings.ReplaceAll(memoryColumns, ",", ",m.")
	sql, args := appendSearchFilter("SELECT "+columns+" FROM memories_fts JOIN memories m ON m.id=memories_fts.mid WHERE memories_fts MATCH ? AND memories_fts.ws=?", []any{strings.Join(quoted, " OR "), ws}, f, "m.")
	sql += " ORDER BY bm25(memories_fts) ASC LIMIT ?"
	args = append(args, f.limit)
	rows, err := s.store.Reader.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, dbError("memory.search_fts", err)
	}
	defer rows.Close()
	out := []Memory{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err == nil {
			out = append(out, m)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, dbError("memory.search_fts", err)
	}
	return out, nil
}
