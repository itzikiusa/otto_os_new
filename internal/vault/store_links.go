package vault

import (
	"context"
	"database/sql"
)

func (s *Store) Outgoing(ctx context.Context, id int64, path string) ([]OutgoingLink, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT raw_target,dst_path,kind,anchor,alias FROM vault_links WHERE vault_id=? AND src_path=? ORDER BY pos", id, path)
	if e != nil {
		return nil, dbError("vault.outgoing", e)
	}
	defer rows.Close()
	out := []OutgoingLink{}
	for rows.Next() {
		var l OutgoingLink
		if e = rows.Scan(&l.RawTarget, &l.DstPath, &l.Kind, &l.Anchor, &l.Alias); e != nil {
			return nil, dbError("vault.outgoing", e)
		}
		out = append(out, l)
	}
	return out, dbError("vault.outgoing", rows.Err())
}

const backlinksJoin = ` FROM vault_links l JOIN vault_notes n ON n.vault_id=l.vault_id AND n.path=l.src_path
	WHERE l.vault_id=? AND l.dst_path=?`
const backlinkRowsQuery = "SELECT DISTINCT l.src_path,n.title,l.kind,n.hash" + backlinksJoin + " ORDER BY l.src_path,l.kind"

func (s *Store) BacklinksHashed(ctx context.Context, id int64, path string) ([]BacklinkHash, error) {
	return readBacklinkRows(ctx, s.reader, backlinkRowsQuery, id, path)
}

func (s *Store) backlinksHashedPage(ctx context.Context, id int64, path string, offset, limit uint64) ([]BacklinkHash, uint64, error) {
	// A concurrent publication must not give the count and rows different snapshots.
	tx, err := s.pool.Reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, dbError("vault.backlinks", err)
	}
	defer tx.Rollback()

	var total int64
	err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM (SELECT DISTINCT l.src_path,l.kind"+backlinksJoin+")", id, path).Scan(&total)
	if err != nil {
		return nil, 0, dbError("vault.backlinks_count", err)
	}
	if offset >= uint64(total) {
		return []BacklinkHash{}, uint64(total), nil
	}
	rows, err := readBacklinkRows(ctx, tx, backlinkRowsQuery+" LIMIT ? OFFSET ?", id, path, int64(limit), int64(offset))
	return rows, uint64(total), err
}

func readBacklinkRows(ctx context.Context, db queryer, query string, args ...any) ([]BacklinkHash, error) {
	rows, e := db.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError("vault.backlinks", e)
	}
	defer rows.Close()
	out := []BacklinkHash{}
	for rows.Next() {
		var v BacklinkHash
		if e = rows.Scan(&v.Path, &v.Title, &v.Kind, &v.Hash); e != nil {
			return nil, dbError("vault.backlinks", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.backlinks", rows.Err())
}
func (s *Store) AllLinksFull(ctx context.Context, id int64) ([]LinkRow, error) {
	return s.linkRows(ctx, "SELECT rowid,src_path,raw_target,dst_path FROM vault_links WHERE vault_id=?", "vault.all_links_full", id)
}
func (s *Store) LinksMentioning(ctx context.Context, id int64, needle string) ([]LinkRow, error) {
	return s.linkRows(ctx, "SELECT rowid,src_path,raw_target,dst_path FROM vault_links WHERE vault_id=? AND instr(lower(raw_target),?)>0", "vault.links_mentioning", id, needle)
}
func (s *Store) linkRows(ctx context.Context, q, op string, args ...any) ([]LinkRow, error) {
	rows, e := s.reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(op, e)
	}
	defer rows.Close()
	out := []LinkRow{}
	for rows.Next() {
		var v LinkRow
		if e = rows.Scan(&v.RowID, &v.Source, &v.Raw, &v.Destination); e != nil {
			return nil, dbError(op, e)
		}
		out = append(out, v)
	}
	return out, dbError(op, rows.Err())
}
func (s *Store) TagCounts(ctx context.Context, id int64) ([]TagCount, error) {
	rows, e := s.reader.QueryContext(ctx, "SELECT tag,COUNT(*) AS c FROM vault_tags WHERE vault_id=? GROUP BY tag ORDER BY c DESC,tag", id)
	if e != nil {
		return nil, dbError("vault.tags", e)
	}
	defer rows.Close()
	out := []TagCount{}
	for rows.Next() {
		var v TagCount
		if e = rows.Scan(&v.Tag, &v.Count); e != nil {
			return nil, dbError("vault.tags", e)
		}
		out = append(out, v)
	}
	return out, dbError("vault.tags", rows.Err())
}
