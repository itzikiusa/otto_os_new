package vault

import "context"

type searchKind uint8

const (
	searchFTS searchKind = iota
	searchLike
	searchFilterOnly
)

type searchMode struct {
	kind searchKind
	text string
}
type SearchFilters struct{ Tag, PathPrefix, OKFType *string }

func (s *Store) searchFiltered(ctx context.Context, id int64, mode searchMode, f SearchFilters, limit int64) ([]SearchHit, error) {
	filter := ""
	if f.PathPrefix != nil {
		filter += " AND substr(n.path,1,length(?))=?"
	}
	if f.OKFType != nil {
		filter += " AND n.okf_type=? COLLATE NOCASE"
	}
	if f.Tag != nil {
		filter += " AND EXISTS (SELECT 1 FROM vault_tags t WHERE t.vault_id=n.vault_id AND t.path=n.path AND (t.tag=? OR substr(t.tag,1,length(?)+1)=? || '/'))"
	}
	args := []any{id}
	var q string
	switch mode.kind {
	case searchFTS:
		q = "SELECT n.path,n.title,n.reserved,snippet(vault_fts,3,'‹','›','…',14),bm25(vault_fts) AS rank FROM vault_fts JOIN vault_notes n ON n.vault_id=? AND n.path=vault_fts.path WHERE vault_fts.vault_id=? AND vault_fts MATCH ?" + filter + " ORDER BY rank LIMIT ?"
		args = append(args, id, mode.text)
	case searchLike:
		q = "SELECT n.path,n.title,n.reserved,n.title,-0.1 AS rank FROM vault_notes n WHERE n.vault_id=? AND (n.title LIKE ? ESCAPE '\\' OR n.path LIKE ? ESCAPE '\\' OR n.description LIKE ? ESCAPE '\\')" + filter + " ORDER BY n.path LIMIT ?"
		pat := "%" + LikeEscape(mode.text) + "%"
		args = append(args, pat, pat, pat)
	case searchFilterOnly:
		q = "SELECT n.path,n.title,n.reserved,n.title,0.0 AS rank FROM vault_notes n WHERE n.vault_id=?" + filter + " ORDER BY n.path LIMIT ?"
	}
	if f.PathPrefix != nil {
		args = append(args, *f.PathPrefix, *f.PathPrefix)
	}
	if f.OKFType != nil {
		args = append(args, *f.OKFType)
	}
	if f.Tag != nil {
		args = append(args, *f.Tag, *f.Tag, *f.Tag)
	}
	args = append(args, limit)
	rows, e := s.reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("vault.search_filtered", e)
	}
	defer rows.Close()
	out := []SearchHit{}
	for rows.Next() {
		var v SearchHit
		var reserved int64
		var rank float64
		if e = rows.Scan(&v.Path, &v.Title, &reserved, &v.Snippet, &rank); e != nil {
			return nil, dbError("vault.search_filtered", e)
		}
		v.Reserved = reserved != 0
		v.Score = -float32(rank)
		out = append(out, v)
	}
	return out, dbError("vault.search_filtered", rows.Err())
}
func (s *Store) Backlinks(ctx context.Context, id int64, path string) ([]SourceBacklink, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT DISTINCT l.src_path,n.title,l.kind FROM vault_links l JOIN vault_notes n ON n.vault_id=l.vault_id AND n.path=l.src_path WHERE l.vault_id=? AND l.dst_path=? ORDER BY l.src_path", id, path)
	if e != nil {
		return nil, dbError("vault.backlinks", e)
	}
	defer rows.Close()
	out := []SourceBacklink{}
	for rows.Next() {
		var v SourceBacklink
		if e = rows.Scan(&v.Path, &v.Title, &v.Kind); e != nil {
			return nil, dbError("vault.backlinks", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.backlinks", rows.Err())
}

type SourceBacklink struct{ Path, Title, Kind string }
