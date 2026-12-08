package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
)

type NoteRow struct {
	Path, Title                                          string
	OKFType, Description                                 *string
	FrontmatterJSON, TagsJSON, AliasesJSON, HeadingsJSON string
	WordCount, Size, MtimeNS                             int64
	Hash                                                 string
	Reserved, HasFrontmatter, ParseError                 bool
	ContentIndexStatus                                   ContentIndexStatus
}
type PreparedNote struct {
	Row   NoteRow
	Links []OutgoingLink
	Body  string
}
type FtsIndexing uint8

const (
	FtsEnabled FtsIndexing = iota
	FtsUnavailable
	FtsRetry
)

type Signature struct {
	Path          string
	Size, MtimeNS int64
}
type LinkDestination struct {
	RowID       int64
	Destination *string
}
type LinkRow struct {
	RowID       int64
	Source, Raw string
	Destination *string
}
type BacklinkHash struct{ Path, Title, Kind, Hash string }

func (s *Store) writeTx(ctx context.Context, begin, commit string, fn func(*sql.Tx) error) error {
	entered := false
	e := s.pool.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; return fn(tx) })
	if e == nil {
		return nil
	}
	var typed core.Error
	if errors.As(e, &typed) {
		return e
	}
	op := begin
	if entered {
		op = commit
	}
	return dbError(op, e)
}

const noteColumns = "path,title,okf_type,description,frontmatter_json,tags_json,aliases_json,headings_json,word_count,size,mtime_ns,hash,reserved,has_frontmatter,parse_error,content_index_status"

func upsertNote(ctx context.Context, tx *sql.Tx, id int64, n NoteRow) error {
	_, e := tx.ExecContext(ctx, "INSERT INTO vault_notes(vault_id,"+noteColumns+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(vault_id,path) DO UPDATE SET title=excluded.title,okf_type=excluded.okf_type,description=excluded.description,frontmatter_json=excluded.frontmatter_json,tags_json=excluded.tags_json,aliases_json=excluded.aliases_json,headings_json=excluded.headings_json,word_count=excluded.word_count,size=excluded.size,mtime_ns=excluded.mtime_ns,hash=excluded.hash,reserved=excluded.reserved,has_frontmatter=excluded.has_frontmatter,parse_error=excluded.parse_error,content_index_status=excluded.content_index_status", id, n.Path, n.Title, n.OKFType, n.Description, n.FrontmatterJSON, n.TagsJSON, n.AliasesJSON, n.HeadingsJSON, n.WordCount, n.Size, n.MtimeNS, n.Hash, n.Reserved, n.HasFrontmatter, n.ParseError, n.ContentIndexStatus.String())
	return dbError("vault.upsert_note", e)
}
func (s *Store) indexNote(ctx context.Context, id int64, n PreparedNote, incoming []LinkDestination, fts FtsIndexing) error {
	err := s.writeTx(ctx, "vault.index.begin", "vault.index.commit", func(tx *sql.Tx) error { return indexNoteConn(ctx, tx, id, n, incoming, fts) })
	if err == nil && s.indexCommitHook != nil {
		s.indexCommitHook()
	}
	return err
}
func (s *Store) indexNotes(ctx context.Context, id int64, notes []PreparedNote, fts FtsIndexing) error {
	err := s.writeTx(ctx, "vault.index.begin", "vault.index.commit", func(tx *sql.Tx) error {
		for _, n := range notes {
			if e := indexNoteConn(ctx, tx, id, n, nil, fts); e != nil {
				return e
			}
		}
		return nil
	})
	if err == nil && s.indexCommitHook != nil {
		s.indexCommitHook()
	}
	return err
}
func stringsJSON(raw string) []string {
	schema := serdejson.Schema{Name: "Strings", Fields: []serdejson.Field{{Name: "items", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}}}
	if _, e := serdejson.Parse([]byte(`{"items":`+raw+`}`), schema); e != nil {
		return []string{}
	}
	var out []string
	if json.Unmarshal([]byte(raw), &out) != nil {
		return []string{}
	}
	return nonnil(out)
}

var headingSchema = serdejson.Schema{Name: "Heading", Fields: []serdejson.Field{{Name: "level", Kind: serdejson.Uint8, Required: true}, {Name: "text", Kind: serdejson.String, Required: true}, {Name: "line", Kind: serdejson.Uint32, Required: true}}}

func headingsJSON(raw string) []Heading {
	schema := serdejson.Schema{Name: "Headings", Fields: []serdejson.Field{{Name: "items", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &headingSchema}}}}
	if _, e := serdejson.Parse([]byte(`{"items":`+raw+`}`), schema); e != nil {
		return []Heading{}
	}
	var rows []json.RawMessage
	if json.Unmarshal([]byte(raw), &rows) != nil {
		return []Heading{}
	}
	out := []Heading{}
	for _, r := range rows {
		fields, e := serdejson.Parse(r, headingSchema)
		if e != nil {
			return []Heading{}
		}
		var h Heading
		_ = json.Unmarshal(fields["level"], &h.Level)
		_ = json.Unmarshal(fields["text"], &h.Text)
		_ = json.Unmarshal(fields["line"], &h.Line)
		out = append(out, h)
	}
	return out
}

func indexNoteConn(ctx context.Context, tx *sql.Tx, id int64, n PreparedNote, incoming []LinkDestination, fts FtsIndexing) error {
	if e := upsertNote(ctx, tx, id, n.Row); e != nil {
		return e
	}
	for _, q := range []string{"DELETE FROM vault_tags WHERE vault_id=? AND path=?", "DELETE FROM vault_links WHERE vault_id=? AND src_path=?"} {
		if _, e := tx.ExecContext(ctx, q, id, n.Row.Path); e != nil {
			return dbError("vault.index.clear", e)
		}
	}
	for _, tag := range stringsJSON(n.Row.TagsJSON) {
		if _, e := tx.ExecContext(ctx, "INSERT INTO vault_tags(vault_id,tag,path) VALUES(?,?,?)", id, tag, n.Row.Path); e != nil {
			return dbError("vault.index.tags", e)
		}
	}
	for pos, l := range n.Links {
		if _, e := tx.ExecContext(ctx, "INSERT INTO vault_links(vault_id,src_path,raw_target,dst_path,kind,anchor,alias,pos) VALUES(?,?,?,?,?,?,?,?)", id, n.Row.Path, l.RawTarget, l.DstPath, l.Kind, l.Anchor, l.Alias, int64(pos)); e != nil {
			return dbError("vault.index.links", e)
		}
	}
	for _, l := range incoming {
		if _, e := tx.ExecContext(ctx, "UPDATE vault_links SET dst_path=? WHERE rowid=? AND vault_id=?", l.Destination, l.RowID, id); e != nil {
			return dbError("vault.index.incoming", e)
		}
	}
	if fts == FtsEnabled {
		return dbError("vault.index.fts", ftsPutConn(ctx, tx, id, n.Row.Path, n.Row.Title, n.Body))
	}
	if fts == FtsRetry {
		_, e := tx.ExecContext(ctx, "UPDATE vault_notes SET mtime_ns=-1 WHERE vault_id=? AND path=?", id, n.Row.Path)
		return dbError("vault.index.fts_pending", e)
	}
	return nil
}
func (s *Store) updateLinkDestinations(ctx context.Context, id int64, changed []LinkDestination) error {
	return s.writeTx(ctx, "vault.links.begin", "vault.links.commit", func(tx *sql.Tx) error {
		for _, c := range changed {
			if _, e := tx.ExecContext(ctx, "UPDATE vault_links SET dst_path=? WHERE rowid=? AND vault_id=?", c.Destination, c.RowID, id); e != nil {
				return dbError("vault.links.resolve", e)
			}
		}
		return nil
	})
}
func (s *Store) RemoveNotesBatch(ctx context.Context, id int64, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	raw, _ := json.Marshal(paths)
	return s.writeTx(ctx, "vault.remove.begin", "vault.remove.commit", func(tx *sql.Tx) error {
		for _, q := range []string{"DELETE FROM vault_notes WHERE vault_id = ? AND path IN (SELECT value FROM json_each(?))", "DELETE FROM vault_links WHERE vault_id = ? AND src_path IN (SELECT value FROM json_each(?))", "DELETE FROM vault_tags WHERE vault_id = ? AND path IN (SELECT value FROM json_each(?))"} {
			if _, e := tx.ExecContext(ctx, q, id, string(raw)); e != nil {
				return dbError("vault.remove_note", e)
			}
		}
		var fts, mapping bool
		if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='vault_fts' AND type='table'),EXISTS(SELECT 1 FROM sqlite_master WHERE name='vault_fts_ids' AND type='table')").Scan(&fts, &mapping); e != nil {
			return dbError("vault.remove.fts_check", e)
		}
		if fts && mapping {
			for _, path := range paths {
				if e := ftsDelConn(ctx, tx, id, path); e != nil {
					return dbError("vault.remove.fts", e)
				}
			}
		} else if fts {
			_, e := tx.ExecContext(ctx, "DELETE FROM vault_fts WHERE vault_id=? AND path IN (SELECT value FROM json_each(?))", id, string(raw))
			return dbError("vault.remove.fts", e)
		}
		return nil
	})
}
func (s *Store) signatures(ctx context.Context, id int64, table, op string) ([]Signature, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT path,size,mtime_ns FROM "+table+" WHERE vault_id=?", id)
	if e != nil {
		return nil, dbError(op, e)
	}
	defer rows.Close()
	out := []Signature{}
	for rows.Next() {
		var v Signature
		if e = rows.Scan(&v.Path, &v.Size, &v.MtimeNS); e != nil {
			return nil, dbError(op, e)
		}
		out = append(out, v)
	}
	return out, dbError(op, rows.Err())
}
func (s *Store) NoteSigs(ctx context.Context, id int64) ([]Signature, error) {
	return s.signatures(ctx, id, "vault_notes", "vault.note_sigs")
}
func (s *Store) FileSigs(ctx context.Context, id int64) ([]Signature, error) {
	return s.signatures(ctx, id, "vault_files", "vault.file_sigs")
}
func placeholders(n int) string {
	if n == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}
func (s *Store) SigsFor(ctx context.Context, id int64, paths []string) (map[string]Signature, error) {
	out := map[string]Signature{}
	for start := 0; start < len(paths); start += 200 {
		chunk := paths[start:min(start+200, len(paths))]
		marks := placeholders(len(chunk))
		args := []any{id}
		for _, p := range chunk {
			args = append(args, p)
		}
		args = append(args, id)
		for _, p := range chunk {
			args = append(args, p)
		}
		rows, e := s.reader.QueryContext(ctx, "SELECT path,size,mtime_ns FROM vault_notes WHERE vault_id=? AND path IN ("+marks+") UNION ALL SELECT path,size,mtime_ns FROM vault_files WHERE vault_id=? AND path IN ("+marks+")", args...)
		if e != nil {
			return nil, dbError("vault.sigs_for", e)
		}
		for rows.Next() {
			var v Signature
			if e = rows.Scan(&v.Path, &v.Size, &v.MtimeNS); e != nil {
				rows.Close()
				return nil, dbError("vault.sigs_for", e)
			}
			out[v.Path] = v
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return nil, dbError("vault.sigs_for", e)
		}
	}
	return out, nil
}

const upsertFileSQL = "INSERT INTO vault_files(vault_id,path,size,mtime_ns) VALUES(?,?,?,?) ON CONFLICT(vault_id,path) DO UPDATE SET size=excluded.size,mtime_ns=excluded.mtime_ns"

func (s *Store) UpsertFile(ctx context.Context, id int64, path string, size, mtime int64) error {
	_, e := s.pool.Writer.ExecContext(ctx, upsertFileSQL, id, path, size, mtime)
	return dbError("vault.upsert_file", e)
}
func (s *Store) UpsertFilesBatch(ctx context.Context, id int64, files []Signature) error {
	if len(files) == 0 {
		return nil
	}
	return s.writeTx(ctx, "vault.upsert_files.begin", "vault.upsert_files.commit", func(tx *sql.Tx) error {
		for _, f := range files {
			if _, e := tx.ExecContext(ctx, upsertFileSQL, id, f.Path, f.Size, f.MtimeNS); e != nil {
				return dbError("vault.upsert_file", e)
			}
		}
		return nil
	})
}
func (s *Store) RemoveFilesBatch(ctx context.Context, id int64, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	raw, _ := json.Marshal(paths)
	_, e := s.pool.Writer.ExecContext(ctx, "DELETE FROM vault_files WHERE vault_id=? AND path IN (SELECT value FROM json_each(?))", id, string(raw))
	return dbError("vault.remove_file", e)
}
func noteMetaFrom(row rowScanner) (NoteMeta, error) {
	var n NoteMeta
	var fm, tags, aliases, headings, status string
	var mtime, reserved, hasFM, parseErr int64
	e := row.Scan(&n.Path, &n.Title, &n.OKFType, &n.Description, &fm, &tags, &aliases, &headings, &n.WordCount, &n.Size, &mtime, &n.Hash, &reserved, &hasFM, &parseErr, &status)
	if e != nil {
		return n, e
	}
	n.Reserved, n.HasFrontmatter, n.ParseError = reserved != 0, hasFM != 0, parseErr != 0
	n.Frontmatter = json.RawMessage("null")
	if v, e := jsonValue([]byte(fm)); e == nil {
		n.Frontmatter = v
	}
	n.Tags = stringsJSON(tags)
	n.Aliases = stringsJSON(aliases)
	n.Headings = headingsJSON(headings)
	if status == "size_limited" {
		n.ContentIndexStatus = ContentSizeLimited
	}
	return n, nil
}
func (s *Store) NoteMeta(ctx context.Context, id int64, path string) (NoteMeta, error) {
	n, e := noteMetaFrom(s.reader.QueryRowContext(ctx, "SELECT "+noteColumns+" FROM vault_notes WHERE vault_id=? AND path=?", id, path))
	if errors.Is(e, sql.ErrNoRows) {
		return n, core.Error{Kind: core.NotFound, Detail: "note " + path}
	}
	return n, dbError("vault.note_meta", e)
}
