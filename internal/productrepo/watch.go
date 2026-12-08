package productrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
)

type WatchAnswer struct{ ID, Answer string }

func (r *Repository) CommitWatchReconcile(ctx context.Context, story string, expected *string, next string, answers []WatchAnswer, questions []NewQuestion, events []NewEvent) error {
	label := "begin watch reconciliation"
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		now := chronotime.Now().RFC3339()
		label = "claim watch cursor"
		result, e := tx.ExecContext(ctx, `UPDATE product_stories SET watch_cursor=?,updated_at=? WHERE id=? AND watch_cursor IS ?`, next, now, story, expected)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return core.Error{Kind: core.Conflict, Detail: "story or watch cursor changed during reconciliation"}
		}
		for _, a := range answers {
			label = "reconcile answer"
			if _, e = tx.ExecContext(ctx, `UPDATE product_questions SET status='answered',answer=?,updated_at=? WHERE id=? AND story_id=? AND status IN('open','posted')`, a.Answer, now, a.ID, story); e != nil {
				return e
			}
		}
		for _, q := range questions {
			if q.StoryID != story {
				return core.Error{Kind: core.Invalid, Detail: "reconcile question belongs to another story"}
			}
			label = "reconcile new question"
			if _, e = tx.ExecContext(ctx, `INSERT INTO product_questions(id,story_id,analysis_id,text,rationale,category,status,answer,posted_ref,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,'open',NULL,NULL,?,?,?)`, core.NewID(), story, q.AnalysisID, q.Text, q.Rationale, q.Category, q.CreatedBy, now, now); e != nil {
				return e
			}
		}
		for _, v := range events {
			if v.StoryID != story {
				return core.Error{Kind: core.Invalid, Detail: "reconcile event belongs to another story"}
			}
			label = "reconcile event"
			if _, e = tx.ExecContext(ctx, `INSERT INTO product_events(id,story_id,section,kind,summary,actor_id,meta_json,created_at) VALUES(?,?,?,?,?,?,?,?)`, core.NewID(), story, v.Section, v.Kind, v.Summary, v.ActorID, v.MetaJSON, now); e != nil {
				return e
			}
		}
		label = "commit watch reconciliation"
		return nil
	})
	if e != nil {
		var c core.Error
		if errors.As(e, &c) {
			return e
		}
		return dbError(label, e)
	}
	return nil
}
