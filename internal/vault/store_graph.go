package vault

import (
	"context"
	"strings"
)

type NoteAttributes struct {
	Title    string
	OKFType  *string
	Reserved bool
}
type NoteSummary struct {
	Path string
	NoteAttributes
}
type NoteLookup struct {
	Path string
	Meta *NoteAttributes
}
type EdgeRow struct{ Source, Destination, Kind string }
type LinkPair struct{ Source, Destination string }
type NoteTag struct{ Path, Tag string }
type DirNote struct {
	Path, Title string
	Description *string
}
type OkfNoteRow struct {
	Path                                 string
	OKFType                              *string
	FrontmatterJSON, HeadingsJSON        string
	Reserved, HasFrontmatter, ParseError bool
}

func (s *Store) AllNotes(ctx context.Context, id int64) ([]NoteSummary, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT path,title,okf_type,reserved FROM vault_notes WHERE vault_id=? ORDER BY path", id)
	if e != nil {
		return nil, dbError("vault.all_notes", e)
	}
	defer rows.Close()
	out := []NoteSummary{}
	for rows.Next() {
		var v NoteSummary
		var reserved int64
		if e = rows.Scan(&v.Path, &v.Title, &v.OKFType, &reserved); e != nil {
			return nil, dbError("vault.all_notes", e)
		}
		v.Reserved = reserved != 0
		out = append(out, v)
	}
	return out, dbError("vault.all_notes", rows.Err())
}
func (s *Store) NotesMetaFor(ctx context.Context, id int64, paths []string) ([]NoteLookup, error) {
	found := map[string]NoteAttributes{}
	for start := 0; start < len(paths); start += 400 {
		chunk := paths[start:min(start+400, len(paths))]
		args := []any{id}
		for _, p := range chunk {
			args = append(args, p)
		}
		rows, e := s.reader.QueryContext(ctx, "SELECT path,title,okf_type,reserved FROM vault_notes WHERE vault_id=? AND path IN ("+placeholders(len(chunk))+")", args...)
		if e != nil {
			return nil, dbError("vault.notes_meta_for", e)
		}
		for rows.Next() {
			var path string
			var v NoteAttributes
			var reserved int64
			if e = rows.Scan(&path, &v.Title, &v.OKFType, &reserved); e != nil {
				rows.Close()
				return nil, dbError("vault.notes_meta_for", e)
			}
			v.Reserved = reserved != 0
			found[path] = v
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, dbError("vault.notes_meta_for", e)
		}
	}
	out := make([]NoteLookup, len(paths))
	for i, p := range paths {
		out[i].Path = p
		if v, ok := found[p]; ok {
			out[i].Meta = &v
			delete(found, p)
		}
	}
	return out, nil
}
func (s *Store) LinkNeighbors(ctx context.Context, id int64, paths []string) ([]LinkPair, error) {
	out := []LinkPair{}
	for start := 0; start < len(paths); start += 400 {
		chunk := paths[start:min(start+400, len(paths))]
		marks := placeholders(len(chunk))
		args := []any{id}
		for _, p := range chunk {
			args = append(args, p)
		}
		args = append(args, id)
		for _, p := range chunk {
			args = append(args, p)
		}
		rows, e := s.reader.QueryContext(ctx, "SELECT src_path,dst_path FROM vault_links WHERE vault_id=? AND src_path IN ("+marks+") AND dst_path IS NOT NULL UNION ALL SELECT src_path,dst_path FROM vault_links WHERE vault_id=? AND dst_path IN ("+marks+")", args...)
		if e != nil {
			return nil, dbError("vault.link_neighbors", e)
		}
		for rows.Next() {
			var v LinkPair
			if e = rows.Scan(&v.Source, &v.Destination); e != nil {
				rows.Close()
				return nil, dbError("vault.link_neighbors", e)
			}
			out = append(out, v)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, dbError("vault.link_neighbors", e)
		}
	}
	return out, nil
}
func (s *Store) NoteTagsFor(ctx context.Context, id int64, paths []string) (map[string][]string, error) {
	out := map[string][]string{}
	for start := 0; start < len(paths); start += 400 {
		chunk := paths[start:min(start+400, len(paths))]
		args := []any{id}
		for _, p := range chunk {
			args = append(args, p)
		}
		rows, e := s.reader.QueryContext(ctx, "SELECT path,tag FROM vault_tags WHERE vault_id=? AND path IN ("+placeholders(len(chunk))+")", args...)
		if e != nil {
			return nil, dbError("vault.note_tags_for", e)
		}
		for rows.Next() {
			var path, tag string
			if e = rows.Scan(&path, &tag); e != nil {
				rows.Close()
				return nil, dbError("vault.note_tags_for", e)
			}
			out[path] = append(out[path], tag)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, dbError("vault.note_tags_for", e)
		}
	}
	return out, nil
}
func (s *Store) AllFilePaths(ctx context.Context, id int64) ([]string, error) {
	return s.stringRows(ctx, "SELECT path FROM vault_files WHERE vault_id=?", "vault.all_files", id)
}
func (s *Store) LinkingSources(ctx context.Context, id int64, path string) ([]string, error) {
	return s.stringRows(ctx, "SELECT DISTINCT src_path FROM vault_links WHERE vault_id=? AND dst_path=?", "vault.linking_sources", id, path)
}
func (s *Store) stringRows(ctx context.Context, q, op string, args ...any) ([]string, error) {
	rows, e := s.reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(op, e)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if e = rows.Scan(&v); e != nil {
			return nil, dbError(op, e)
		}
		out = append(out, v)
	}
	return out, dbError(op, rows.Err())
}
func (s *Store) AllEdges(ctx context.Context, id int64) ([]EdgeRow, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT src_path,dst_path,kind FROM vault_links WHERE vault_id=? AND dst_path IS NOT NULL", id)
	if e != nil {
		return nil, dbError("vault.all_edges", e)
	}
	defer rows.Close()
	out := []EdgeRow{}
	for rows.Next() {
		var v EdgeRow
		if e = rows.Scan(&v.Source, &v.Destination, &v.Kind); e != nil {
			return nil, dbError("vault.all_edges", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.all_edges", rows.Err())
}
func (s *Store) AllGhostEdges(ctx context.Context, id int64) ([]LinkPair, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT src_path,raw_target FROM vault_links WHERE vault_id=? AND dst_path IS NULL", id)
	if e != nil {
		return nil, dbError("vault.ghost_edges", e)
	}
	defer rows.Close()
	out := []LinkPair{}
	for rows.Next() {
		var v LinkPair
		if e = rows.Scan(&v.Source, &v.Destination); e != nil {
			return nil, dbError("vault.ghost_edges", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.ghost_edges", rows.Err())
}
func (s *Store) AllNoteTags(ctx context.Context, id int64) ([]NoteTag, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT path,tag FROM vault_tags WHERE vault_id=?", id)
	if e != nil {
		return nil, dbError("vault.note_tags", e)
	}
	defer rows.Close()
	out := []NoteTag{}
	for rows.Next() {
		var v NoteTag
		if e = rows.Scan(&v.Path, &v.Tag); e != nil {
			return nil, dbError("vault.note_tags", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.note_tags", rows.Err())
}
func (s *Store) OKFRows(ctx context.Context, id int64) ([]OkfNoteRow, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT path,okf_type,frontmatter_json,headings_json,reserved,has_frontmatter,parse_error FROM vault_notes WHERE vault_id=? ORDER BY path", id)
	if e != nil {
		return nil, dbError("vault.okf_rows", e)
	}
	defer rows.Close()
	out := []OkfNoteRow{}
	for rows.Next() {
		var v OkfNoteRow
		var r, f, p int64
		if e = rows.Scan(&v.Path, &v.OKFType, &v.FrontmatterJSON, &v.HeadingsJSON, &r, &f, &p); e != nil {
			return nil, dbError("vault.okf_rows", e)
		}
		v.Reserved, v.HasFrontmatter, v.ParseError = r != 0, f != 0, p != 0
		out = append(out, v)
	}
	return out, dbError("vault.okf_rows", rows.Err())
}
func LikeEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "%", `\%`)
	return strings.ReplaceAll(s, "_", `\_`)
}
func (s *Store) DirNotes(ctx context.Context, id int64, dir string) ([]DirNote, error) {
	pattern := "%"
	depth := 0
	if dir != "" {
		pattern = LikeEscape(dir) + "/%"
		depth = len(dir) + 1
	}
	rows, e := s.reader.QueryContext(ctx, "SELECT path,title,description FROM vault_notes WHERE vault_id=? AND path LIKE ? ESCAPE '\\' AND reserved=0 ORDER BY path", id, pattern)
	if e != nil {
		return nil, dbError("vault.dir_notes", e)
	}
	defer rows.Close()
	out := []DirNote{}
	for rows.Next() {
		var v DirNote
		if e = rows.Scan(&v.Path, &v.Title, &v.Description); e != nil {
			return nil, dbError("vault.dir_notes", e)
		}
		if !strings.Contains(v.Path[depth:], "/") {
			out = append(out, v)
		}
	}
	return out, dbError("vault.dir_notes", rows.Err())
}
