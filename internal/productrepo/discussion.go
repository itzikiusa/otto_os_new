package productrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
)

const questionColumns = `id,story_id,analysis_id,text,rationale,category,status,answer,posted_ref,created_by,created_at,updated_at`
const noteColumns = `id,story_id,section,body,author_id,created_at,updated_at`
const eventColumns = `id,story_id,section,kind,summary,actor_id,meta_json,created_at`

func scanQuestion(row rowScanner, label string) (v ProductQuestion, e error) {
	var a, b string
	e = row.Scan(&v.ID, &v.StoryID, &v.AnalysisID, &v.Text, &v.Rationale, &v.Category, &v.Status, &v.Answer, &v.PostedRef, &v.CreatedBy, &a, &b)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(a)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(b)
	return
}
func scanNote(row rowScanner, label string) (v ProductNote, e error) {
	var a, b string
	e = row.Scan(&v.ID, &v.StoryID, &v.Section, &v.Body, &v.AuthorID, &a, &b)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(a)
	if e != nil {
		return v, e
	}
	v.UpdatedAt, e = timestamp(b)
	return
}
func scanEvent(row rowScanner, label string) (v ProductEvent, e error) {
	var a string
	e = row.Scan(&v.ID, &v.StoryID, &v.Section, &v.Kind, &v.Summary, &v.ActorID, &v.MetaJSON, &a)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(a)
	return
}
func (r *Repository) write(ctx context.Context, label, query string, args ...any) error {
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, query, args...); return e })
	if e != nil {
		return dbError(label, e)
	}
	return nil
}
func (r *Repository) CreateQuestion(ctx context.Context, q NewQuestion) (ProductQuestion, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create question", `INSERT INTO product_questions(id,story_id,analysis_id,text,rationale,category,status,answer,posted_ref,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,'open',NULL,NULL,?,?,?)`, id, q.StoryID, q.AnalysisID, q.Text, q.Rationale, q.Category, q.CreatedBy, now, now)
	if e != nil {
		return ProductQuestion{}, e
	}
	return r.GetQuestion(ctx, id)
}
func (r *Repository) GetQuestion(ctx context.Context, id string) (ProductQuestion, error) {
	return scanQuestion(r.store.Reader.QueryRowContext(ctx, `SELECT `+questionColumns+` FROM product_questions WHERE id=?`, id), "get question")
}
func (r *Repository) ListQuestions(ctx context.Context, story string) ([]ProductQuestion, error) {
	return queryList(ctx, r, "list questions", `SELECT `+questionColumns+` FROM product_questions WHERE story_id=? ORDER BY created_at`, scanQuestion, story)
}
func (r *Repository) UpdateQuestion(ctx context.Context, id string, p QuestionPatch) (ProductQuestion, error) {
	v, e := r.GetQuestion(ctx, id)
	if e != nil {
		return v, e
	}
	assign(&v.Text, p.Text)
	assign(&v.Rationale, p.Rationale)
	assign(&v.Category, p.Category)
	assign(&v.Status, p.Status)
	assign(&v.Answer, p.Answer)
	assign(&v.PostedRef, p.PostedRef)
	e = r.write(ctx, "update question", `UPDATE product_questions SET text=?,rationale=?,category=?,status=?,answer=?,posted_ref=?,updated_at=? WHERE id=?`, v.Text, v.Rationale, v.Category, v.Status, v.Answer, v.PostedRef, chronotime.Now().RFC3339(), id)
	if e != nil {
		return v, e
	}
	return r.GetQuestion(ctx, id)
}
func (r *Repository) DeleteQuestion(ctx context.Context, id string) error {
	return r.write(ctx, "delete question", `DELETE FROM product_questions WHERE id=?`, id)
}
func (r *Repository) CreateNote(ctx context.Context, n NewNote) (ProductNote, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "create note", `INSERT INTO product_notes(id,story_id,section,body,author_id,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, id, n.StoryID, n.Section, n.Body, n.AuthorID, now, now)
	if e != nil {
		return ProductNote{}, e
	}
	return r.GetNote(ctx, id)
}
func (r *Repository) GetNote(ctx context.Context, id string) (ProductNote, error) {
	return scanNote(r.store.Reader.QueryRowContext(ctx, `SELECT `+noteColumns+` FROM product_notes WHERE id=?`, id), "get note")
}
func (r *Repository) ListNotes(ctx context.Context, story string) ([]ProductNote, error) {
	return queryList(ctx, r, "list notes", `SELECT `+noteColumns+` FROM product_notes WHERE story_id=? ORDER BY created_at`, scanNote, story)
}
func (r *Repository) UpdateNote(ctx context.Context, id, body string) (ProductNote, error) {
	e := r.write(ctx, "update note", `UPDATE product_notes SET body=?,updated_at=? WHERE id=?`, body, chronotime.Now().RFC3339(), id)
	if e != nil {
		return ProductNote{}, e
	}
	return r.GetNote(ctx, id)
}
func (r *Repository) DeleteNote(ctx context.Context, id string) error {
	return r.write(ctx, "delete note", `DELETE FROM product_notes WHERE id=?`, id)
}
func (r *Repository) AddEvent(ctx context.Context, v NewEvent) (ProductEvent, error) {
	id := core.NewID()
	e := r.write(ctx, "add event", `INSERT INTO product_events(id,story_id,section,kind,summary,actor_id,meta_json,created_at) VALUES(?,?,?,?,?,?,?,?)`, id, v.StoryID, v.Section, v.Kind, v.Summary, v.ActorID, v.MetaJSON, chronotime.Now().RFC3339())
	if e != nil {
		return ProductEvent{}, e
	}
	return scanEvent(r.store.Reader.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM product_events WHERE id=?`, id), "get event")
}
func (r *Repository) ListEvents(ctx context.Context, story string, section *string) ([]ProductEvent, error) {
	q := `SELECT ` + eventColumns + ` FROM product_events WHERE story_id=?`
	label := "list events"
	args := []any{story}
	if section != nil {
		q += ` AND section=?`
		args = append(args, *section)
		label = "list events by section"
	}
	q += ` ORDER BY created_at`
	return queryList(ctx, r, label, q, scanEvent, args...)
}

// queryList shares row iteration only; callers supply source-specific SQL and typed scanners.
func queryList[T any](ctx context.Context, r *Repository, label, query string, scan func(rowScanner, string) (T, error), args ...any) ([]T, error) {
	rows, e := r.store.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, e := scan(rows, label)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	return out, nil
}
