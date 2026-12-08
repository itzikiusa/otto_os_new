package designhall

import (
	"context"
	"database/sql"
	"encoding/json"
	"otto/internal/core"
)

func rawArray(raw json.RawMessage) []json.RawMessage {
	var a []json.RawMessage
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	return a
}
func rawStringField(raw json.RawMessage, key string) *string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	v := obj[key]
	if len(v) == 0 || v[0] != '"' {
		return nil
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return nil
	}
	return &s
}
func (s *Store) InsertSignal(ctx context.Context, n NewSignal) (DesignSignal, error) {
	id, stamp := core.NewID(), nowStamp()
	payload, e := valueString(n.Payload)
	if e != nil {
		return DesignSignal{}, e
	}
	e = s.write(ctx, "design.signal.begin", "design.signal.commit", func(tx *sql.Tx) error {
		if n.VersionID != nil {
			if e := requireVersionOn(ctx, tx, n.ArtifactID, *n.VersionID); e != nil {
				return e
			}
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO design_signals(id,workspace_id,artifact_id,version_id,kind,actor_kind,actor_id,session_id,payload_json,created_at)VALUES(?,?,?,?,?,?,?,?,?,?)`, id, n.WorkspaceID, n.ArtifactID, n.VersionID, n.Kind, n.ActorKind, n.ActorID, n.SessionID, payload, stamp)
		if e != nil {
			return databaseError("design.signal.insert", e)
		}
		return nil
	})
	if e != nil {
		return DesignSignal{}, e
	}
	v, e := scanSignal(s.pool.Reader.QueryRowContext(ctx, signalSelect+` WHERE id=?`, id))
	if e != nil {
		return DesignSignal{}, wrapDB("design.signal.get", e)
	}
	return v, nil
}

const signalSelect = `SELECT id,workspace_id,artifact_id,version_id,kind,actor_kind,actor_id,session_id,payload_json,created_at FROM design_signals`

func scanSignal(row rowScanner) (DesignSignal, error) {
	var v DesignSignal
	var raw, created string
	e := row.Scan(&v.ID, &v.WorkspaceID, &v.ArtifactID, &v.VersionID, &v.Kind, &v.ActorKind, &v.ActorID, &v.SessionID, &raw, &created)
	if e != nil {
		return v, e
	}
	v.Payload = jsonOr(raw, []byte(`{}`))
	v.CreatedAt, e = timestamp(created)
	return v, e
}
func (s *Store) ListSignals(ctx context.Context, workspaces *[]string, artifact, kind, since *string, limit int64) ([]DesignSignal, error) {
	out := []DesignSignal{}
	q := signalSelect + ` WHERE 1=1`
	args := []any{}
	if workspaces != nil {
		if len(*workspaces) == 0 {
			return out, nil
		}
		q += ` AND workspace_id IN(` + placeholders(len(*workspaces)) + `)`
		for _, w := range *workspaces {
			args = append(args, w)
		}
	}
	for _, item := range []struct {
		clause string
		value  *string
	}{{` AND artifact_id=?`, artifact}, {` AND kind=?`, kind}, {` AND created_at>=?`, since}} {
		if item.value != nil {
			q += item.clause
			args = append(args, *item.value)
		}
	}
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, e := s.pool.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, databaseError("design.signal.list", e)
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanSignal(rows)
		if e != nil {
			return nil, wrapDB("design.signal.list", e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError("design.signal.list", e)
	}
	return out, nil
}
func (s *Store) InsertPublish(ctx context.Context, n NewPublish) (DesignPublish, error) {
	id, stamp := core.NewID(), nowStamp()
	pins, e := valueString(n.PinnedSet)
	if e != nil {
		return DesignPublish{}, e
	}
	e = s.write(ctx, "design.publish.begin", "design.publish.commit", func(tx *sql.Tx) error {
		if e := requireVersionOn(ctx, tx, n.ArtifactID, n.VersionID); e != nil {
			return e
		}
		for _, item := range rawArray([]byte(pins)) {
			a, v := rawStringField(item, "artifact_id"), rawStringField(item, "version_id")
			if a != nil && v != nil {
				if e := requireVersionOn(ctx, tx, *a, *v); e != nil {
					return e
				}
			}
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO design_publishes(id,artifact_id,version_id,target,url,pinned_set_json,created_by,created_at)VALUES(?,?,?,?,?,?,?,?)`, id, n.ArtifactID, n.VersionID, n.Target, n.URL, pins, n.CreatedBy, stamp)
		if e != nil {
			return databaseError("design.publish.insert", e)
		}
		return nil
	})
	if e != nil {
		return DesignPublish{}, e
	}
	v, e := scanPublish(s.pool.Reader.QueryRowContext(ctx, publishSelect+` WHERE id=?`, id))
	if e != nil {
		return DesignPublish{}, wrapDB("design.publish.get", e)
	}
	return v, nil
}

const publishSelect = `SELECT id,artifact_id,version_id,target,url,pinned_set_json,created_by,created_at FROM design_publishes`

func scanPublish(row rowScanner) (DesignPublish, error) {
	var v DesignPublish
	var raw, created string
	e := row.Scan(&v.ID, &v.ArtifactID, &v.VersionID, &v.Target, &v.URL, &raw, &v.CreatedBy, &created)
	if e != nil {
		return v, e
	}
	v.PinnedSet = jsonOr(raw, []byte(`[]`))
	v.CreatedAt, e = timestamp(created)
	return v, e
}
func (s *Store) ListPublishes(ctx context.Context, id string) ([]DesignPublish, error) {
	rows, e := s.pool.Reader.QueryContext(ctx, publishSelect+` WHERE artifact_id=? ORDER BY created_at DESC`, id)
	if e != nil {
		return nil, databaseError("design.publish.list", e)
	}
	defer rows.Close()
	out := []DesignPublish{}
	for rows.Next() {
		v, e := scanPublish(rows)
		if e != nil {
			return nil, wrapDB("design.publish.list", e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, databaseError("design.publish.list", e)
	}
	return out, nil
}
