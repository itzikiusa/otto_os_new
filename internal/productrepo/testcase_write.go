package productrepo

import (
	"context"
	"database/sql"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

const testcaseColumns = `id,run_id,story_id,title,category,priority,steps_json,status,review_note,order_idx,created_at,updated_at`
const testcaseRunColumns = `id,story_id,status,confluence_page_id,confluence_url,created_by,created_at`

func scanTestcase(row rowScanner, label string) (v ProductTestcase, e error) {
	var a, b string
	e = row.Scan(&v.ID, &v.RunID, &v.StoryID, &v.Title, &v.Category, &v.Priority, &v.StepsJSON, &v.Status, &v.ReviewNote, &v.OrderIdx, &a, &b)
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
func scanTestcaseRun(row rowScanner, label string) (v ProductTestcaseRun, e error) {
	var a string
	e = row.Scan(&v.ID, &v.StoryID, &v.Status, &v.ConfluencePageID, &v.ConfluenceURL, &v.CreatedBy, &a)
	if e != nil {
		return v, dbError(label, e)
	}
	v.CreatedAt, e = timestamp(a)
	return
}
func (r *Repository) CreateTestcaseRun(ctx context.Context, story, by string) (ProductTestcaseRun, error) {
	id := core.NewID()
	e := r.write(ctx, "create testcase run", `INSERT INTO product_testcase_runs(id,story_id,status,confluence_page_id,confluence_url,created_by,created_at) VALUES(?,?,'draft',NULL,NULL,?,?)`, id, story, by, chronotime.Now().RFC3339())
	if e != nil {
		return ProductTestcaseRun{}, e
	}
	return r.GetTestcaseRun(ctx, id)
}
func (r *Repository) ListTestcaseRuns(ctx context.Context, story string) ([]ProductTestcaseRun, error) {
	return queryList(ctx, r, "list testcase runs", `SELECT `+testcaseRunColumns+` FROM product_testcase_runs WHERE story_id=? ORDER BY created_at DESC`, scanTestcaseRun, story)
}
func (r *Repository) SetTestcaseRun(ctx context.Context, id string, status, page, url *string) (ProductTestcaseRun, error) {
	v, e := r.GetTestcaseRun(ctx, id)
	if e != nil {
		return v, e
	}
	assign(&v.Status, status)
	if page != nil {
		v.ConfluencePageID = page
	}
	if url != nil {
		v.ConfluenceURL = url
	}
	e = r.write(ctx, "set testcase run", `UPDATE product_testcase_runs SET status=?,confluence_page_id=?,confluence_url=? WHERE id=?`, v.Status, v.ConfluencePageID, v.ConfluenceURL, id)
	if e != nil {
		return v, e
	}
	return r.GetTestcaseRun(ctx, id)
}
func (r *Repository) AddTestcase(ctx context.Context, v NewTestcase) (ProductTestcase, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e := r.write(ctx, "add testcase", `INSERT INTO product_testcases(id,run_id,story_id,title,category,priority,steps_json,status,review_note,order_idx,created_at,updated_at) VALUES(?,?,?,?,?,?,?,'draft',NULL,?,?,?)`, id, v.RunID, v.StoryID, v.Title, v.Category, v.Priority, v.StepsJSON, v.OrderIdx, now, now)
	if e != nil {
		return ProductTestcase{}, e
	}
	return r.GetTestcase(ctx, id)
}
func (r *Repository) GetTestcase(ctx context.Context, id string) (ProductTestcase, error) {
	return scanTestcase(r.store.Reader.QueryRowContext(ctx, `SELECT `+testcaseColumns+` FROM product_testcases WHERE id=?`, id), "get testcase")
}
func (r *Repository) UpdateTestcase(ctx context.Context, id string, p TestcasePatch) (ProductTestcase, error) {
	v, e := r.GetTestcase(ctx, id)
	if e != nil {
		return v, e
	}
	assign(&v.Title, p.Title)
	assign(&v.Category, p.Category)
	assign(&v.Priority, p.Priority)
	assign(&v.StepsJSON, p.StepsJSON)
	assign(&v.Status, p.Status)
	assign(&v.ReviewNote, p.ReviewNote)
	assign(&v.OrderIdx, p.OrderIdx)
	e = r.write(ctx, "update testcase", `UPDATE product_testcases SET title=?,category=?,priority=?,steps_json=?,status=?,review_note=?,order_idx=?,updated_at=? WHERE id=?`, v.Title, v.Category, v.Priority, v.StepsJSON, v.Status, v.ReviewNote, v.OrderIdx, chronotime.Now().RFC3339(), id)
	if e != nil {
		return v, e
	}
	return r.GetTestcase(ctx, id)
}
func (r *Repository) CountTestcasesForStory(ctx context.Context, story string) (int64, error) {
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM product_testcases WHERE story_id=?`, story).Scan(&n)
	if e != nil {
		return 0, dbError("count testcases for story", e)
	}
	return n, nil
}
func (r *Repository) ListTestcasesForRuns(ctx context.Context, runs []string) (map[string][]ProductTestcase, error) {
	out := map[string][]ProductTestcase{}
	for start := 0; start < len(runs); start += 500 {
		end := start + 500
		if end > len(runs) {
			end = len(runs)
		}
		args := []any{}
		for _, id := range runs[start:end] {
			args = append(args, id)
		}
		list, e := queryList(ctx, r, "list testcases for runs", `SELECT `+testcaseColumns+` FROM product_testcases WHERE run_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+`) ORDER BY run_id,order_idx,created_at`, scanTestcase, args...)
		if e != nil {
			return nil, e
		}
		for _, v := range list {
			out[v.RunID] = append(out[v.RunID], v)
		}
	}
	return out, nil
}
func (r *Repository) ApproveRunTestcases(ctx context.Context, run string) error {
	return r.write(ctx, "approve run testcases", `UPDATE product_testcases SET status='approved',updated_at=? WHERE run_id=? AND status='draft'`, chronotime.Now().RFC3339(), run)
}
func (r *Repository) BulkApproveTestcases(ctx context.Context, run string, ids []string) (uint64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	now := chronotime.Now().RFC3339()
	var total uint64
	label := "bulk approve begin"
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			label = "bulk approve testcase"
			result, e := tx.ExecContext(ctx, `UPDATE product_testcases SET status='approved',updated_at=? WHERE id=? AND run_id=? AND status='draft'`, now, id, run)
			if e != nil {
				return e
			}
			n, e := result.RowsAffected()
			if e != nil {
				return e
			}
			total += uint64(n)
		}
		label = "bulk approve commit"
		return nil
	})
	if e != nil {
		return 0, dbError(label, e)
	}
	return total, nil
}
func (r *Repository) ReorderTestcases(ctx context.Context, run string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	now := chronotime.Now().RFC3339()
	label := "reorder testcases begin"
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		for i, id := range ids {
			label = "reorder testcase row"
			if _, e := tx.ExecContext(ctx, `UPDATE product_testcases SET order_idx=?,updated_at=? WHERE id=? AND run_id=?`, int64(i), now, id, run); e != nil {
				return e
			}
		}
		label = "reorder testcases commit"
		return nil
	})
	if e != nil {
		return dbError(label, e)
	}
	return nil
}
