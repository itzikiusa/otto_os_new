package designhall

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type SearchRow struct {
	Artifact DesignArtifact
	Snippet  string
	Score    float64
}

func FTSMatch(query string) *string {
	lower := cases.Lower(language.Und).String(query)
	parts := strings.FieldsFunc(lower, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Properties["Other_Alphabetic"], r))
	})
	terms := []string{}
	for _, part := range parts {
		if utf8.RuneCountInString(part) >= 2 {
			terms = append(terms, `"`+part+`"`)
			if len(terms) == 16 {
				break
			}
		}
	}
	if len(terms) == 0 {
		return nil
	}
	terms[len(terms)-1] += "*"
	value := strings.Join(terms, " ")
	return &value
}
func appendArtifactWhere(f ArtifactFilter, q string, args []any) (string, []any) {
	if f.Workspaces != nil {
		q += ` AND a.workspace_id IN(` + placeholders(len(*f.Workspaces)) + `)`
		for _, id := range *f.Workspaces {
			args = append(args, id)
		}
	}
	for _, item := range []struct {
		column string
		value  *string
	}{{"project_id", f.ProjectID}, {"studio", f.Studio}, {"format", f.Format}} {
		if item.value != nil {
			q += ` AND a.` + item.column + `=?`
			args = append(args, *item.value)
		}
	}
	if f.Status != nil {
		q += ` AND a.status=?`
		args = append(args, *f.Status)
	} else if !f.IncludeArchived {
		q += ` AND a.status!='archived'`
	}
	if f.StoryID != nil {
		if f.IncludeChildren {
			q += ` AND EXISTS(SELECT 1 FROM design_links l WHERE l.src_artifact_id=a.id AND l.dst_kind='story' AND(l.dst_id=? OR l.dst_id IN(SELECT s.id FROM product_stories s WHERE s.parent_id=?)))`
			args = append(args, *f.StoryID, *f.StoryID)
		} else {
			q += ` AND EXISTS(SELECT 1 FROM design_links l WHERE l.src_artifact_id=a.id AND l.dst_kind='story' AND l.dst_id=?)`
			args = append(args, *f.StoryID)
		}
	}
	for _, item := range []struct {
		clause string
		value  *string
	}{{` AND a.created_by_kind=?`, f.AuthorKind}, {` AND a.updated_at>=?`, f.Since}, {` AND a.updated_at<=?`, f.Until}} {
		if item.value != nil {
			q += item.clause
			args = append(args, *item.value)
		}
	}
	return q, args
}

const statusOrder = `CASE a.status WHEN 'shipped' THEN 0 WHEN 'approved' THEN 1 WHEN 'review' THEN 2 WHEN 'draft' THEN 3 ELSE 4 END`

type artifactTail struct {
	row     rowScanner
	snippet *string
	rank    *float64
}

func (r artifactTail) Scan(dest ...any) error { return r.row.Scan(append(dest, r.snippet, r.rank)...) }
func (s *Store) Search(ctx context.Context, query string, f ArtifactFilter) ([]SearchRow, error) {
	if f.Workspaces != nil && len(*f.Workspaces) == 0 {
		return []SearchRow{}, nil
	}
	match := FTSMatch(query)
	if match == nil {
		rows, e := s.ListArtifacts(ctx, f)
		if e != nil {
			return nil, e
		}
		out := make([]SearchRow, 0, len(rows))
		for _, a := range rows {
			out = append(out, SearchRow{Artifact: a})
		}
		return out, nil
	}
	out, e := s.searchFTS(ctx, *match, f)
	if e == nil {
		return out, nil
	}
	if strings.Contains(e.Error(), "no such table") {
		return s.searchLike(ctx, query, f)
	}
	return nil, wrapDB("design.search", e)
}
func (s *Store) searchFTS(ctx context.Context, match string, f ArtifactFilter) ([]SearchRow, error) {
	inner, args := appendArtifactWhere(f, `SELECT design_search_fts.rowid AS rid,bm25(design_search_fts) AS rank,a.status AS st FROM design_search_fts JOIN design_artifacts a ON a.id=design_search_fts.artifact_id WHERE design_search_fts MATCH ?`, []any{match})
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	inner += ` ORDER BY ` + statusOrder + `,rank LIMIT ? OFFSET ?`
	args = append(args, f.EffectiveLimit(), offset, match)
	selectPart := strings.SplitN(artifactSelect, " FROM design_artifacts", 2)[0]
	q := `WITH page AS(` + inner + `) ` + selectPart + `,snippet(design_search_fts,-1,'‹','›','…',12),page.rank FROM page JOIN design_search_fts ON design_search_fts.rowid=page.rid JOIN design_artifacts a ON a.id=design_search_fts.artifact_id LEFT JOIN design_versions v ON v.id=a.head_version_id WHERE design_search_fts MATCH ? ORDER BY ` + statusOrder + `,page.rank`
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []SearchRow{}
	for rows.Next() {
		var snip string
		var rank float64
		a, e := scanArtifact(artifactTail{rows, &snip, &rank})
		if e != nil {
			return nil, e
		}
		out = append(out, SearchRow{*a, snip, -rank})
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	return out, nil
}
func (s *Store) searchLike(ctx context.Context, query string, f ArtifactFilter) ([]SearchRow, error) {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(strings.TrimSpace(query))
	needle := "%" + escaped + "%"
	q, args := appendArtifactWhere(f, artifactSelect+` WHERE(a.title LIKE ? ESCAPE '\' OR a.tags_json LIKE ? ESCAPE '\')`, []any{needle, needle})
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	q += ` ORDER BY ` + statusOrder + `,a.updated_at DESC LIMIT ? OFFSET ?`
	args = append(args, f.EffectiveLimit(), offset)
	rows, e := s.artifactRows(ctx, "design.search", q, args...)
	if e != nil {
		return nil, e
	}
	out := make([]SearchRow, 0, len(rows))
	for _, a := range rows {
		out = append(out, SearchRow{Artifact: a})
	}
	return out, nil
}
