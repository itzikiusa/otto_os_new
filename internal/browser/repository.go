package browser

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
)

func repoError(label string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func uniqueCredential(label string, err error) error {
	var se sqlite3.Error
	if errors.As(err, &se) && (se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
		return core.Error{Kind: core.Conflict, Detail: "a credential for this domain and username already exists"}
	}
	return repoError(label, err)
}
func checkStore(s *state.Store) error {
	if s == nil || s.Reader == nil || s.Writer == nil {
		return fmt.Errorf("browser: state store is required")
	}
	return nil
}
func writeRepo(ctx context.Context, s *state.Store, label, query string, args ...any) error {
	return repoError(label, s.WithWrite(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, query, args...); return err }))
}

type rowScanner interface{ Scan(...any) error }

func scanTab(row rowScanner) (Tab, error) {
	var v Tab
	err := scanBrowserRow(row, &v.ID, &v.WorkspaceID, &v.URL, &v.Title, &v.Mode, &v.CreatedAt)
	return v, err
}
func scanAnnotation(row rowScanner) (Annotation, error) {
	var v Annotation
	err := scanBrowserRow(row, &v.ID, &v.WorkspaceID, &v.TabID, &v.URL, &v.Selector, &v.Excerpt, &v.Text, &v.Comment, &v.Color, &v.CreatedAt)
	return v, err
}
func scanCredential(row rowScanner) (Credential, error) {
	var v Credential
	var enabled int64
	err := scanBrowserRow(row, &v.ID, &v.WorkspaceID, &v.Domain, &v.Username, &v.KeychainRef, &enabled, &v.Notes, &v.CreatedAt, &v.LastUsedAt)
	v.AllowAgentUse = enabled != 0
	return v, err
}

const tabColumns = "id,workspace_id,url,title,mode,created_at"
const annotationColumns = "id,workspace_id,tab_id,url,selector,excerpt,text,comment,color,created_at"
const credentialColumns = "id,workspace_id,domain,username,keychain_ref,allow_agent_use,notes,created_at,last_used_at"

type TabsRepo struct{ store *state.Store }

func NewTabsRepo(s *state.Store) (*TabsRepo, error) {
	if err := checkStore(s); err != nil {
		return nil, err
	}
	return &TabsRepo{s}, nil
}
func (r *TabsRepo) Create(ctx context.Context, n NewTab) (Tab, error) {
	id := core.NewID()
	stamp := chronotime.Now().RFC3339()
	err := writeRepo(ctx, r.store, "create browser tab", `INSERT INTO browser_tabs(id,workspace_id,url,title,mode,created_at) VALUES(?,?,?,'','reader',?)`, id, n.WorkspaceID, n.URL, stamp)
	if err != nil {
		return Tab{}, err
	}
	v, ok, err := r.Get(ctx, id)
	if err == nil && !ok {
		err = repoError("browser tab", sql.ErrNoRows)
	}
	return v, err
}
func (r *TabsRepo) Get(ctx context.Context, id string) (Tab, bool, error) {
	v, err := scanTab(r.store.Reader.QueryRowContext(ctx, "SELECT "+tabColumns+" FROM browser_tabs WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Tab{}, false, nil
	}
	return v, err == nil, repoError("browser tab", err)
}
func (r *TabsRepo) List(ctx context.Context, workspace string) ([]Tab, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+tabColumns+" FROM browser_tabs WHERE workspace_id=? ORDER BY created_at", workspace)
	if err != nil {
		return nil, repoError("browser tabs", err)
	}
	defer rows.Close()
	out := []Tab{}
	for rows.Next() {
		v, e := scanTab(rows)
		if e != nil {
			return nil, repoError("browser tabs", e)
		}
		out = append(out, v)
	}
	return out, repoError("browser tabs", rows.Err())
}
func (r *TabsRepo) UpdateNav(ctx context.Context, id, url, title string) error {
	return writeRepo(ctx, r.store, "update browser tab nav", "UPDATE browser_tabs SET url=?,title=? WHERE id=?", url, title, id)
}
func (r *TabsRepo) SetMode(ctx context.Context, id, mode string) error {
	return writeRepo(ctx, r.store, "update browser tab mode", "UPDATE browser_tabs SET mode=? WHERE id=?", mode, id)
}
func (r *TabsRepo) Delete(ctx context.Context, id string) error {
	return writeRepo(ctx, r.store, "delete browser tab", "DELETE FROM browser_tabs WHERE id=?", id)
}

type AnnotationsRepo struct{ store *state.Store }

func NewAnnotationsRepo(s *state.Store) (*AnnotationsRepo, error) {
	if err := checkStore(s); err != nil {
		return nil, err
	}
	return &AnnotationsRepo{s}, nil
}
func (r *AnnotationsRepo) Create(ctx context.Context, n NewAnnotation) (Annotation, error) {
	id := core.NewID()
	err := writeRepo(ctx, r.store, "create browser annotation", `INSERT INTO browser_annotations(id,workspace_id,tab_id,url,selector,excerpt,text,comment,color,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, n.WorkspaceID, n.TabID, n.URL, n.Selector, n.Excerpt, n.Text, n.Comment, n.Color, chronotime.Now().RFC3339())
	if err != nil {
		return Annotation{}, err
	}
	v, ok, err := r.Get(ctx, id)
	if err == nil && !ok {
		err = repoError("browser annotation", sql.ErrNoRows)
	}
	return v, err
}
func (r *AnnotationsRepo) Get(ctx context.Context, id string) (Annotation, bool, error) {
	v, err := scanAnnotation(r.store.Reader.QueryRowContext(ctx, "SELECT "+annotationColumns+" FROM browser_annotations WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Annotation{}, false, nil
	}
	return v, err == nil, repoError("browser annotation", err)
}
func (r *AnnotationsRepo) list(ctx context.Context, workspace string, url *string) ([]Annotation, error) {
	q := "SELECT " + annotationColumns + " FROM browser_annotations WHERE workspace_id=?"
	args := []any{workspace}
	if url != nil {
		q += " AND url=?"
		args = append(args, *url)
	}
	q += " ORDER BY created_at"
	rows, err := r.store.Reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, repoError("browser annotations", err)
	}
	defer rows.Close()
	out := []Annotation{}
	for rows.Next() {
		v, e := scanAnnotation(rows)
		if e != nil {
			return nil, repoError("browser annotations", e)
		}
		out = append(out, v)
	}
	return out, repoError("browser annotations", rows.Err())
}
func (r *AnnotationsRepo) List(ctx context.Context, workspace string) ([]Annotation, error) {
	return r.list(ctx, workspace, nil)
}
func (r *AnnotationsRepo) ListForURL(ctx context.Context, workspace, url string) ([]Annotation, error) {
	return r.list(ctx, workspace, &url)
}
func (r *AnnotationsRepo) UpdateComment(ctx context.Context, id, comment string) error {
	return writeRepo(ctx, r.store, "update browser annotation comment", "UPDATE browser_annotations SET comment=? WHERE id=?", comment, id)
}
func (r *AnnotationsRepo) Delete(ctx context.Context, id string) error {
	return writeRepo(ctx, r.store, "delete browser annotation", "DELETE FROM browser_annotations WHERE id=?", id)
}

type CredentialsRepo struct{ store *state.Store }

func NewCredentialsRepo(s *state.Store) (*CredentialsRepo, error) {
	if err := checkStore(s); err != nil {
		return nil, err
	}
	return &CredentialsRepo{s}, nil
}
func (r *CredentialsRepo) Create(ctx context.Context, n NewCredential) (Credential, error) {
	err := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO browser_credentials(id,workspace_id,domain,username,keychain_ref,allow_agent_use,notes,created_at,last_used_at) VALUES(?,?,?,?,?,?,?,?,NULL)`, n.ID, n.WorkspaceID, n.Domain, n.Username, n.KeychainRef, n.AllowAgentUse, n.Notes, chronotime.Now().RFC3339())
		return e
	})
	if err != nil {
		return Credential{}, uniqueCredential("create browser credential", err)
	}
	v, ok, err := r.Get(ctx, n.ID)
	if err == nil && !ok {
		err = core.Error{Kind: core.Internal, Detail: "browser credential vanished after insert"}
	}
	return v, err
}
func (r *CredentialsRepo) Get(ctx context.Context, id string) (Credential, bool, error) {
	v, err := scanCredential(r.store.Reader.QueryRowContext(ctx, "SELECT "+credentialColumns+" FROM browser_credentials WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Credential{}, false, nil
	}
	return v, err == nil, repoError("browser credential", err)
}
func (r *CredentialsRepo) List(ctx context.Context, workspace string) ([]Credential, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+credentialColumns+" FROM browser_credentials WHERE workspace_id=? ORDER BY domain,username", workspace)
	if err != nil {
		return nil, repoError("browser credentials", err)
	}
	defer rows.Close()
	out := []Credential{}
	for rows.Next() {
		v, e := scanCredential(rows)
		if e != nil {
			return nil, repoError("browser credentials", e)
		}
		out = append(out, v)
	}
	return out, repoError("browser credentials", rows.Err())
}
func (r *CredentialsRepo) Update(ctx context.Context, id string, p CredentialPatch) (Credential, error) {
	v, ok, err := r.Get(ctx, id)
	if err != nil {
		return Credential{}, err
	}
	if !ok {
		return Credential{}, core.Error{Kind: core.NotFound, Detail: "browser credential " + id}
	}
	if p.Username != nil {
		v.Username = *p.Username
	}
	if p.AllowAgentUse != nil {
		v.AllowAgentUse = *p.AllowAgentUse
	}
	if p.Notes != nil {
		v.Notes = *p.Notes
	}
	err = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE browser_credentials SET username=?,allow_agent_use=?,notes=? WHERE id=?`, v.Username, v.AllowAgentUse, v.Notes, id)
		return e
	})
	if err != nil {
		return Credential{}, uniqueCredential("update browser credential", err)
	}
	v, ok, err = r.Get(ctx, id)
	if err == nil && !ok {
		err = core.Error{Kind: core.NotFound, Detail: "browser credential " + id}
	}
	return v, err
}
func (r *CredentialsRepo) TouchLastUsed(ctx context.Context, id string) error {
	return writeRepo(ctx, r.store, "touch browser credential", "UPDATE browser_credentials SET last_used_at=? WHERE id=?", chronotime.Now().RFC3339(), id)
}
func (r *CredentialsRepo) Delete(ctx context.Context, id string) error {
	return writeRepo(ctx, r.store, "delete browser credential", "DELETE FROM browser_credentials WHERE id=?", id)
}
func NormalizeDomain(raw string) string {
	return asciiLower(strings.TrimRight(strings.TrimSpace(raw), "."))
}
func MatchDomain(host, domain string) bool {
	h, d := NormalizeDomain(host), NormalizeDomain(domain)
	return d != "" && (h == d || strings.HasSuffix(h, "."+d))
}
