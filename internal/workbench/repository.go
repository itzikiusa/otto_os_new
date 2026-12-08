package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"strings"
	"unicode/utf8"
)

type Repository struct{ store *state.Store }

func New(store *state.Store) *Repository            { return &Repository{store: store} }
func (r *Repository) UsesStore(s *state.Store) bool { return r != nil && s != nil && r.store == s }
func ContentDigest(data []byte) string              { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func invalid(s string) error                        { return core.Error{Kind: core.Invalid, Detail: s} }
func dbError(label string, e error) error {
	var converted core.Error
	if errors.As(e, &converted) {
		return e
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func sourceTime(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", raw, e)}
	}
	return v, nil
}
func checkName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", invalid("name is required")
	}
	if utf8.RuneCountInString(s) > 200 {
		return "", invalid("name is too long (max 200 characters)")
	}
	return s, nil
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func checkLanguage(s string) (string, error) {
	s = asciiLower(strings.TrimSpace(s))
	valid := len(s) > 0 && len(s) <= 32
	for _, c := range []byte(s) {
		valid = valid && (c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("-_+.", rune(c)))
	}
	if !valid {
		return "", invalid("language must be 1-32 chars of [a-z0-9-_+.]")
	}
	return s, nil
}
func checkFolder(s string) (string, error) {
	s = strings.Trim(strings.TrimSpace(s), "/")
	if len(s) > 300 {
		return "", invalid("invalid folder")
	}
	for _, v := range strings.Split(s, "/") {
		if v == ".." {
			return "", invalid("invalid folder")
		}
	}
	return s, nil
}
func checkTags(tags []string) (string, error) {
	if len(tags) > 32 {
		return "", invalid("too many or too long tags (max 32 × 64 chars)")
	}
	clean := []string{}
	for _, s := range tags {
		if utf8.RuneCountInString(s) > 64 {
			return "", invalid("too many or too long tags (max 32 × 64 chars)")
		}
		s = strings.TrimSpace(s)
		if s != "" {
			clean = append(clean, s)
		}
	}
	b, e := orderedjson.Marshal(clean)
	if e != nil {
		return "", dbError("encode workbench tags", e)
	}
	return string(b), nil
}
func checkScope(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s != ScopeGlobal && s != ScopeWorkspace {
		return "", invalid("scope must be `workspace` or `global`")
	}
	return s, nil
}
func checkContent(s string) error {
	if len(s) > MaxContentBytes {
		return invalid(fmt.Sprintf("content too large (%d bytes, max %d)", len(s), MaxContentBytes))
	}
	return nil
}
func value[T any](p *T, fallback T) T {
	if p != nil {
		return *p
	}
	return fallback
}
func validateOptional(p *string, f func(string) (string, error)) (*string, error) {
	if p == nil {
		return nil, nil
	}
	v, e := f(*p)
	return &v, e
}

const visible = "owner_id = ? AND (workspace_id = ? OR scope = 'global')"
const docColumns = "id,workspace_id,owner_id,scope,name,language,pinned,folder,tags_json,size,rev,content_hash,created_at,updated_at,deleted_at"
const revisionColumns = "seq,kind,content_hash,size,created_at,updated_at,saves,restored_from"

type scanner interface{ Scan(...any) error }
type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func scanDoc(row scanner) (Doc, error) {
	var d Doc
	var pinned int64
	var tags, created, updated string
	var deleted *string
	e := row.Scan(&d.ID, &d.WorkspaceID, &d.OwnerID, &d.Scope, &d.Name, &d.Language, &pinned, &d.Folder, &tags, &d.Size, &d.Rev, &d.ContentHash, &created, &updated, &deleted)
	if e != nil {
		return d, e
	}
	d.Pinned = pinned != 0
	d.Tags = []string{}
	if _, e = serdejson.ParseValue([]byte(tags)); e == nil {
		if e = json.Unmarshal([]byte(tags), &d.Tags); e != nil || d.Tags == nil {
			d.Tags = []string{}
		}
	}
	d.CreatedAt, e = sourceTime(created)
	if e != nil {
		return d, e
	}
	d.UpdatedAt, e = sourceTime(updated)
	if e != nil {
		return d, e
	}
	if deleted != nil {
		v, e := sourceTime(*deleted)
		if e != nil {
			return d, e
		}
		d.DeletedAt = &v
	}
	return d, nil
}
func scanRevision(row scanner) (Revision, error) {
	var v Revision
	var c, u string
	e := row.Scan(&v.Seq, &v.Kind, &v.ContentHash, &v.Size, &c, &u, &v.Saves, &v.RestoredFrom)
	if e != nil {
		return v, e
	}
	v.CreatedAt, e = sourceTime(c)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = sourceTime(u)
	return v, e
}
func docFrom(ctx context.Context, q queryer, ws, owner, id string) (Doc, error) {
	v, e := scanDoc(q.QueryRowContext(ctx, "SELECT "+docColumns+" FROM workbench_docs WHERE id = ? AND "+visible, id, owner, ws))
	if errors.Is(e, sql.ErrNoRows) {
		return v, core.Error{Kind: core.NotFound, Detail: "workbench doc " + id}
	}
	if e != nil {
		return v, dbError("get workbench doc", e)
	}
	return v, nil
}
func (r *Repository) write(ctx context.Context, commit string, fn func(*sql.Tx) error) error {
	begun := false
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { begun = true; return fn(tx) })
	if e == nil {
		return nil
	}
	var c core.Error
	if errors.As(e, &c) {
		return e
	}
	if begun {
		return dbError("commit workbench "+commit, e)
	}
	return dbError("lock workbench", e)
}
func putBlob(ctx context.Context, tx *sql.Tx, content string) (string, error) {
	h := ContentDigest([]byte(content))
	_, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO workbench_blobs (hash,content,size) VALUES (?,?,?)", h, content, len(content))
	if e != nil {
		return "", dbError("store workbench blob", e)
	}
	return h, nil
}
func gcBlob(ctx context.Context, tx *sql.Tx, h string) error {
	_, e := tx.ExecContext(ctx, `DELETE FROM workbench_blobs WHERE hash=?1 AND NOT EXISTS(SELECT 1 FROM workbench_revisions WHERE content_hash=?1) AND NOT EXISTS(SELECT 1 FROM workbench_docs WHERE content_hash=?1)`, h)
	if e != nil {
		return dbError("gc workbench blob", e)
	}
	return nil
}
func (r *Repository) List(ctx context.Context, ws, owner string, trash bool) ([]Doc, error) {
	query := "SELECT " + docColumns + " FROM workbench_docs WHERE " + visible + " AND deleted_at IS NULL ORDER BY pinned DESC,updated_at DESC"
	if trash {
		query = "SELECT " + docColumns + " FROM workbench_docs WHERE " + visible + " AND deleted_at IS NOT NULL ORDER BY deleted_at DESC"
	}
	rows, e := r.store.Reader.QueryContext(ctx, query, owner, ws)
	if e != nil {
		return nil, dbError("list workbench docs", e)
	}
	defer rows.Close()
	out := []Doc{}
	for rows.Next() {
		d, e := scanDoc(rows)
		if e != nil {
			return nil, dbError("list workbench docs", e)
		}
		out = append(out, d)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list workbench docs", e)
	}
	return out, nil
}
func (r *Repository) Create(ctx context.Context, ws, owner string, req NewDoc) (DocFull, error) {
	return r.CreateAt(ctx, ws, owner, req, chronotime.Now())
}
func (r *Repository) CreateAt(ctx context.Context, ws, owner string, req NewDoc, now chronotime.Time) (DocFull, error) {
	var out DocFull
	name, e := checkName(req.Name)
	if e != nil {
		return out, e
	}
	lang, e := checkLanguage(value(req.Language, "auto"))
	if e != nil {
		return out, e
	}
	folder, e := checkFolder(value(req.Folder, ""))
	if e != nil {
		return out, e
	}
	tags, e := checkTags(value(req.Tags, []string{}))
	if e != nil {
		return out, e
	}
	scope, e := checkScope(value(req.Scope, ScopeWorkspace))
	if e != nil {
		return out, e
	}
	content := value(req.Content, "")
	if e = checkContent(content); e != nil {
		return out, e
	}
	id := core.NewID()
	stamp := now.RFC3339()
	e = r.write(ctx, "create", func(tx *sql.Tx) error {
		h, e := putBlob(ctx, tx, content)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO workbench_docs(id,workspace_id,owner_id,scope,name,language,pinned,folder,tags_json,content_hash,size,rev,created_at,updated_at,deleted_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,1,?,?,NULL)`, id, ws, owner, scope, name, lang, value(req.Pinned, false), folder, tags, h, len(content), stamp, stamp)
		if e != nil {
			return dbError("create workbench doc", e)
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO workbench_revisions(doc_id,seq,kind,content_hash,size,created_at,updated_at,saves,restored_from) VALUES(?,1,'create',?,?,?,?,1,NULL)`, id, h, len(content), stamp, stamp)
		if e != nil {
			return dbError("create workbench revision", e)
		}
		out.Doc, e = docFrom(ctx, tx, ws, owner, id)
		out.Content = content
		return e
	})
	return out, e
}
func (r *Repository) GetMeta(ctx context.Context, ws, owner, id string) (Doc, error) {
	return docFrom(ctx, r.store.Reader, ws, owner, id)
}
func (r *Repository) blob(ctx context.Context, h string) (string, error) {
	var content string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT content FROM workbench_blobs WHERE hash=?", h).Scan(&content)
	if errors.Is(e, sql.ErrNoRows) {
		return "", core.Error{Kind: core.Internal, Detail: "workbench blob " + h + " missing"}
	}
	if e != nil {
		return "", dbError("read workbench blob", e)
	}
	return content, nil
}
func (r *Repository) Get(ctx context.Context, ws, owner, id string) (DocFull, error) {
	d, e := r.GetMeta(ctx, ws, owner, id)
	if e != nil {
		return DocFull{}, e
	}
	c, e := r.blob(ctx, d.ContentHash)
	return DocFull{Doc: d, Content: c}, e
}
func recordRevision(ctx context.Context, tx *sql.Tx, doc Doc, content, kind string, restoredFrom *int64, now chronotime.Time) error {
	hash := ContentDigest([]byte(content))
	stamp := now.RFC3339()
	if hash == doc.ContentHash && kind != "restore" {
		if kind == "checkpoint" {
			_, e := tx.ExecContext(ctx, `UPDATE workbench_revisions SET kind='checkpoint',updated_at=? WHERE doc_id=? AND kind='auto' AND seq=(SELECT MAX(seq) FROM workbench_revisions WHERE doc_id=?)`, stamp, doc.ID, doc.ID)
			if e != nil {
				return dbError("seal workbench burst", e)
			}
		}
		return nil
	}
	if _, e := putBlob(ctx, tx, content); e != nil {
		return e
	}
	latest, e := scanRevision(tx.QueryRowContext(ctx, "SELECT "+revisionColumns+" FROM workbench_revisions WHERE doc_id=? ORDER BY seq DESC LIMIT 1", doc.ID))
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return dbError("latest workbench revision", e)
	}
	exists := e == nil
	delta, _ := chronotime.NewDelta(-CoalesceSeconds, 0)
	cutoff, e := now.CheckedAdd(delta)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: e.Error()}
	}
	coalesce := exists && kind == "auto" && latest.Kind == "auto" && latest.CreatedAt.After(cutoff)
	seq := latest.Seq + 1
	if coalesce {
		seq = latest.Seq
		_, e = tx.ExecContext(ctx, `UPDATE workbench_revisions SET content_hash=?,size=?,updated_at=?,saves=saves+1 WHERE doc_id=? AND seq=?`, hash, len(content), stamp, doc.ID, seq)
		if e != nil {
			return dbError("coalesce workbench revision", e)
		}
	} else {
		_, e = tx.ExecContext(ctx, `INSERT INTO workbench_revisions(doc_id,seq,kind,content_hash,size,created_at,updated_at,saves,restored_from) VALUES(?,?,?,?,?,?,?,1,?)`, doc.ID, seq, kind, hash, len(content), stamp, stamp, restoredFrom)
		if e != nil {
			return dbError("append workbench revision", e)
		}
	}
	_, e = tx.ExecContext(ctx, "UPDATE workbench_docs SET content_hash=?,size=?,rev=?,updated_at=? WHERE id=?", hash, len(content), seq, stamp, doc.ID)
	if e != nil {
		return dbError("update workbench doc content", e)
	}
	if coalesce && latest.ContentHash != hash {
		return gcBlob(ctx, tx, latest.ContentHash)
	}
	return nil
}
func (r *Repository) Update(ctx context.Context, ws, owner, id string, p Patch) (Doc, error) {
	return r.UpdateAt(ctx, ws, owner, id, p, chronotime.Now())
}
func (r *Repository) UpdateAt(ctx context.Context, ws, owner, id string, p Patch, now chronotime.Time) (Doc, error) {
	var out Doc
	name, e := validateOptional(p.Name, checkName)
	if e != nil {
		return out, e
	}
	lang, e := validateOptional(p.Language, checkLanguage)
	if e != nil {
		return out, e
	}
	folder, e := validateOptional(p.Folder, checkFolder)
	if e != nil {
		return out, e
	}
	var tags *string
	if p.Tags != nil {
		v, e := checkTags(*p.Tags)
		if e != nil {
			return out, e
		}
		tags = &v
	}
	scope, e := validateOptional(p.Scope, checkScope)
	if e != nil {
		return out, e
	}
	if p.Content != nil {
		if e = checkContent(*p.Content); e != nil {
			return out, e
		}
	}
	e = r.write(ctx, "update", func(tx *sql.Tx) error {
		doc, e := docFrom(ctx, tx, ws, owner, id)
		if e != nil {
			return e
		}
		if doc.DeletedAt != nil {
			return core.Error{Kind: core.Conflict, Detail: "doc is in the trash — restore it first"}
		}
		if p.IfHash != nil && p.Content != nil && *p.IfHash != doc.ContentHash {
			return core.Error{Kind: core.Conflict, Detail: "stale: the doc changed since this buffer was loaded"}
		}
		meta := name != nil || lang != nil || folder != nil || tags != nil || scope != nil || p.Pinned != nil
		if meta {
			var home *string
			if scope != nil && *scope == ScopeWorkspace {
				home = &ws
			}
			_, e = tx.ExecContext(ctx, `UPDATE workbench_docs SET name=COALESCE(?,name),language=COALESCE(?,language),folder=COALESCE(?,folder),tags_json=COALESCE(?,tags_json),pinned=COALESCE(?,pinned),scope=COALESCE(?,scope),workspace_id=COALESCE(?,workspace_id),updated_at=? WHERE id=?`, name, lang, folder, tags, p.Pinned, scope, home, now.RFC3339(), id)
			if e != nil {
				return dbError("update workbench doc", e)
			}
		}
		if p.Content != nil {
			kind := "auto"
			if p.Checkpoint {
				kind = "checkpoint"
			}
			if e = recordRevision(ctx, tx, doc, *p.Content, kind, nil, now); e != nil {
				return e
			}
		}
		out, e = docFrom(ctx, tx, ws, owner, id)
		return e
	})
	return out, e
}
func (r *Repository) Trash(ctx context.Context, ws, owner, id string) (Doc, error) {
	now := chronotime.Now().RFC3339()
	return r.setDeleted(ctx, ws, owner, id, &now)
}
func (r *Repository) Restore(ctx context.Context, ws, owner, id string) (Doc, error) {
	return r.setDeleted(ctx, ws, owner, id, nil)
}
func (r *Repository) setDeleted(ctx context.Context, ws, owner, id string, at *string) (Doc, error) {
	var out Doc
	e := r.write(ctx, "trash", func(tx *sql.Tx) error {
		if _, e := docFrom(ctx, tx, ws, owner, id); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, "UPDATE workbench_docs SET deleted_at=? WHERE id=?", at, id); e != nil {
			return dbError("trash workbench doc", e)
		}
		var e error
		out, e = docFrom(ctx, tx, ws, owner, id)
		return e
	})
	return out, e
}
func (r *Repository) Purge(ctx context.Context, ws, owner, id string) error {
	return r.write(ctx, "purge", func(tx *sql.Tx) error {
		d, e := docFrom(ctx, tx, ws, owner, id)
		if e != nil {
			return e
		}
		if d.DeletedAt == nil {
			return core.Error{Kind: core.Conflict, Detail: "only a trashed doc can be permanently deleted"}
		}
		rows, e := tx.QueryContext(ctx, "SELECT DISTINCT content_hash FROM workbench_revisions WHERE doc_id=?", id)
		if e != nil {
			return dbError("purge workbench hashes", e)
		}
		hashes := []string{}
		for rows.Next() {
			var h string
			if e = rows.Scan(&h); e != nil {
				rows.Close()
				return dbError("purge workbench hashes", e)
			}
			hashes = append(hashes, h)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return dbError("purge workbench hashes", e)
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM workbench_revisions WHERE doc_id=?", id); e != nil {
			return dbError("purge workbench revisions", e)
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM workbench_docs WHERE id=?", id); e != nil {
			return dbError("purge workbench doc", e)
		}
		for _, h := range append(hashes, d.ContentHash) {
			if e = gcBlob(ctx, tx, h); e != nil {
				return e
			}
		}
		return nil
	})
}
func (r *Repository) ListRevisions(ctx context.Context, ws, owner, id string, limit int64, before *int64) ([]Revision, error) {
	if _, e := r.GetMeta(ctx, ws, owner, id); e != nil {
		return nil, e
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	q := "SELECT " + revisionColumns + " FROM workbench_revisions WHERE doc_id=?"
	args := []any{id}
	if before != nil {
		q += " AND seq<?"
		args = append(args, *before)
	}
	q += " ORDER BY seq DESC LIMIT ?"
	args = append(args, limit)
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("list workbench revisions", e)
	}
	defer rows.Close()
	out := []Revision{}
	for rows.Next() {
		v, e := scanRevision(rows)
		if e != nil {
			return nil, dbError("list workbench revisions", e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list workbench revisions", e)
	}
	return out, nil
}
func (r *Repository) GetRevision(ctx context.Context, ws, owner, id string, seq int64) (RevisionDetail, error) {
	if _, e := r.GetMeta(ctx, ws, owner, id); e != nil {
		return RevisionDetail{}, e
	}
	v, e := scanRevision(r.store.Reader.QueryRowContext(ctx, "SELECT "+revisionColumns+" FROM workbench_revisions WHERE doc_id=? AND seq=?", id, seq))
	if errors.Is(e, sql.ErrNoRows) {
		return RevisionDetail{}, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("revision %d", seq)}
	}
	if e != nil {
		return RevisionDetail{}, dbError("get workbench revision", e)
	}
	content, e := r.blob(ctx, v.ContentHash)
	return RevisionDetail{DocID: id, Revision: v, Content: content}, e
}
func (r *Repository) RestoreRevision(ctx context.Context, ws, owner, id string, seq int64) (DocFull, error) {
	old, e := r.GetRevision(ctx, ws, owner, id, seq)
	if e != nil {
		return DocFull{}, e
	}
	var out DocFull
	e = r.write(ctx, "restore", func(tx *sql.Tx) error {
		doc, e := docFrom(ctx, tx, ws, owner, id)
		if e != nil {
			return e
		}
		if doc.DeletedAt != nil {
			return core.Error{Kind: core.Conflict, Detail: "doc is in the trash — restore it first"}
		}
		if e = recordRevision(ctx, tx, doc, old.Content, "restore", &seq, chronotime.Now()); e != nil {
			return e
		}
		out.Doc, e = docFrom(ctx, tx, ws, owner, id)
		out.Content = old.Content
		return e
	})
	return out, e
}
func (r *Repository) Diff(ctx context.Context, ws, owner, id string, from int64, to *int64) (Diff, error) {
	a, e := r.GetRevision(ctx, ws, owner, id, from)
	if e != nil {
		return Diff{}, e
	}
	var b string
	if to == nil {
		v, e := r.Get(ctx, ws, owner, id)
		if e != nil {
			return Diff{}, e
		}
		b = v.Content
	} else {
		v, e := r.GetRevision(ctx, ws, owner, id, *to)
		if e != nil {
			return Diff{}, e
		}
		b = v.Content
	}
	lines := LineDiff(a.Content, b)
	out := Diff{DocID: id, From: from, To: to, Lines: lines}
	for _, v := range lines {
		if v.Op == "add" {
			out.Added++
		}
		if v.Op == "del" {
			out.Removed++
		}
	}
	return out, nil
}
func scanAsset(row scanner) (Asset, error) {
	var a Asset
	var raw string
	e := row.Scan(&a.ID, &a.Mime, &a.Size, &a.SHA256, &raw)
	if e != nil {
		return a, e
	}
	a.CreatedAt, e = sourceTime(raw)
	return a, e
}
func (r *Repository) PutAsset(ctx context.Context, ws, owner, mime string, data []byte) (Asset, error) {
	if len(data) == 0 || len(data) > MaxAssetBytes {
		return Asset{}, invalid(fmt.Sprintf("asset must be 1..=%d bytes", MaxAssetBytes))
	}
	h := ContentDigest(data)
	v, e := scanAsset(r.store.Reader.QueryRowContext(ctx, "SELECT id,mime,size,sha256,created_at FROM workbench_assets WHERE workspace_id=? AND owner_id=? AND sha256=? LIMIT 1", ws, owner, h))
	if e == nil {
		return v, nil
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return Asset{}, dbError("find workbench asset", e)
	}
	v = Asset{ID: core.NewID(), Mime: mime, Size: int64(len(data)), SHA256: h, CreatedAt: chronotime.Now()}
	_, e = r.store.Writer.ExecContext(ctx, "INSERT INTO workbench_assets(id,workspace_id,owner_id,mime,size,sha256,data,created_at) VALUES(?,?,?,?,?,?,?,?)", v.ID, ws, owner, mime, len(data), h, data, v.CreatedAt.RFC3339())
	if e != nil {
		return Asset{}, dbError("store workbench asset", e)
	}
	return v, nil
}
func (r *Repository) GetAsset(ctx context.Context, ws, owner, id string) (Asset, []byte, error) {
	var a Asset
	var body []byte
	var raw string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT id,mime,size,sha256,created_at,data FROM workbench_assets WHERE id=? AND owner_id=?", id, owner).Scan(&a.ID, &a.Mime, &a.Size, &a.SHA256, &raw, &body)
	if errors.Is(e, sql.ErrNoRows) {
		return a, nil, core.Error{Kind: core.NotFound, Detail: "workbench asset " + id}
	}
	if e != nil {
		return a, nil, dbError("get workbench asset", e)
	}
	a.CreatedAt, e = sourceTime(raw)
	return a, body, e
}
func (r *Repository) FindByName(ctx context.Context, ws, owner, name string) (*Doc, error) {
	d, e := scanDoc(r.store.Reader.QueryRowContext(ctx, "SELECT "+docColumns+" FROM workbench_docs WHERE "+visible+" AND name=? AND deleted_at IS NULL ORDER BY updated_at DESC LIMIT 1", owner, ws, name))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("find workbench doc", e)
	}
	return &d, nil
}
