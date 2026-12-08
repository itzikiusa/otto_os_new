package apiclient

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

// Repository owns feature-specific SQL; workspace predicates are explicit even
// when callers have already performed the HTTP role check.
type Repository struct{ store *state.Store }

func NewRepository(store *state.Store) *Repository { return &Repository{store: store} }
func repoError(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}
func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func decodeValue(s string) any     { var v any; _ = decodeWireValue([]byte(s), &v); return v }

type scanner interface{ Scan(...any) error }

func scanCollection(row scanner) (Collection, error) {
	var c Collection
	var created string
	e := row.Scan(&c.ID, &c.WorkspaceID, &c.Name, &c.ParentID, &c.Position, &created)
	if e == nil {
		c.CreatedAt, e = chronotime.ParseRFC3339(created)
	}
	return c, e
}

const collectionColumns = "id,workspace_id,name,parent_id,position,created_at"

func (r *Repository) ListCollections(ctx context.Context, wid string) ([]Collection, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+collectionColumns+" FROM api_collections WHERE workspace_id=? ORDER BY position,name", wid)
	if e != nil {
		return nil, repoError("api collections", e)
	}
	defer rows.Close()
	out := []Collection{}
	for rows.Next() {
		v, e := scanCollection(rows)
		if e != nil {
			return nil, repoError("api collection", e)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func validateParent(ctx context.Context, tx *sql.Tx, wid, id string, parent *string) error {
	if parent == nil {
		return nil
	}
	var parentWS string
	if e := tx.QueryRowContext(ctx, "SELECT workspace_id FROM api_collections WHERE id=?", *parent).Scan(&parentWS); e != nil || parentWS != wid {
		return invalid("parent_id is not a collection of this workspace")
	}
	if id != "" {
		var cycle bool
		e := tx.QueryRowContext(ctx, "WITH RECURSIVE descendants(id) AS (SELECT id FROM api_collections WHERE id=? UNION SELECT c.id FROM api_collections c JOIN descendants d ON c.parent_id=d.id) SELECT EXISTS(SELECT 1 FROM descendants WHERE id=?)", id, *parent).Scan(&cycle)
		if e != nil {
			return repoError("collection cycle", e)
		}
		if cycle {
			return invalid("parent_id would create a collection cycle")
		}
	}
	return nil
}
func (r *Repository) SaveCollection(ctx context.Context, wid, id string, in UpsertCollection) (Collection, error) {
	var result Collection
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		create := id == ""
		if create {
			id = core.NewID()
		} else {
			old, e := scanCollection(tx.QueryRowContext(ctx, "SELECT "+collectionColumns+" FROM api_collections WHERE workspace_id=? AND id=?", wid, id))
			if e != nil {
				return repoError("api collection", e)
			}
			if (old.ParentID == nil && in.ParentID == nil) || (old.ParentID != nil && in.ParentID != nil && *old.ParentID == *in.ParentID) {
				_, e = tx.ExecContext(ctx, "UPDATE api_collections SET name=? WHERE workspace_id=? AND id=?", in.Name, wid, id)
				if e != nil {
					return repoError("update collection", e)
				}
				result, e = scanCollection(tx.QueryRowContext(ctx, "SELECT "+collectionColumns+" FROM api_collections WHERE id=?", id))
				return e
			}
		}
		if e := validateParent(ctx, tx, wid, id, in.ParentID); e != nil {
			return e
		}
		if create {
			var count int64
			if e := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM api_collections WHERE workspace_id=?", wid).Scan(&count); e != nil {
				return e
			}
			if _, e := tx.ExecContext(ctx, "INSERT INTO api_collections(id,workspace_id,name,parent_id,position,created_at) VALUES(?,?,?,?,?,?)", id, wid, in.Name, in.ParentID, count, chronotime.Now().RFC3339()); e != nil {
				return repoError("create collection", e)
			}
		} else {
			if _, e := tx.ExecContext(ctx, "UPDATE api_collections SET name=?,parent_id=? WHERE workspace_id=? AND id=?", in.Name, in.ParentID, wid, id); e != nil {
				return repoError("update collection", e)
			}
		}
		var e error
		result, e = scanCollection(tx.QueryRowContext(ctx, "SELECT "+collectionColumns+" FROM api_collections WHERE id=?", id))
		return e
	})
	return result, e
}
func (r *Repository) DeleteCollection(ctx context.Context, wid, id string) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var present string
		if e := tx.QueryRowContext(ctx, "SELECT id FROM api_collections WHERE workspace_id=? AND id=?", wid, id).Scan(&present); e != nil {
			return repoError("api collection", e)
		}
		_, e := tx.ExecContext(ctx, "DELETE FROM api_collections WHERE workspace_id=? AND id=?", wid, id)
		return e
	})
}

const requestColumns = "id,workspace_id,collection_id,name,method,url,headers_json,query_json,body_mode,body,auth_json,ssh_connection_id,extras_json,position,created_at,updated_at"

func scanRequest(row scanner) (Request, error) {
	var q Request
	var created, updated string
	var headers, query, auth string
	var extras sql.NullString
	e := row.Scan(&q.ID, &q.WorkspaceID, &q.CollectionID, &q.Name, &q.Method, &q.URL, &headers, &query, &q.BodyMode, &q.Body, &auth, &q.SSHConnectionID, &extras, &q.Position, &created, &updated)
	if e != nil {
		return q, e
	}
	order, orderErr := captureRequestValues(map[string]json.RawMessage{"headers": json.RawMessage(headers), "query": json.RawMessage(query), "auth": json.RawMessage(auth)})
	if orderErr != nil {
		return q, core.Error{Kind: core.Internal, Detail: "bad json column: " + orderErr.Error()}
	}
	q.valueOrder = order
	order.assign(&q.Headers, &q.Query, &q.Auth)
	if extras.Valid {
		if _, err := serdejson.ParseValue([]byte(extras.String)); err != nil {
			return q, core.Error{Kind: core.Internal, Detail: "bad json column: " + err.Error()}
		}
		q.Extras = decodeValue(extras.String)
	}
	q.CreatedAt, e = chronotime.ParseRFC3339(created)
	if e == nil {
		q.UpdatedAt, e = chronotime.ParseRFC3339(updated)
	}
	return q, e
}
func (r *Repository) GetRequest(ctx context.Context, wid, id string) (Request, error) {
	q, e := scanRequest(r.store.Reader.QueryRowContext(ctx, "SELECT "+requestColumns+" FROM api_requests WHERE workspace_id=? AND id=?", wid, id))
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) {
			return q, e
		}
		return q, repoError("api request", e)
	}
	return q, nil
}
func (r *Repository) ListRequests(ctx context.Context, wid string, collection *string) ([]Request, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+requestColumns+" FROM api_requests WHERE workspace_id=? AND (? IS NULL OR collection_id=?) ORDER BY position,name", wid, collection, collection)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		q, e := scanRequest(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// SaveRequest is the low-level repository write, like source ApiClientRepo.
// Credential-bearing routes must use SaveSecureRequest instead.
func (r *Repository) SaveRequest(ctx context.Context, wid, id string, in UpsertRequest) (Request, error) {
	return r.saveRequest(ctx, wid, id, in, false)
}
func (r *Repository) saveRequest(ctx context.Context, wid, id string, in UpsertRequest, forceCreate bool) (Request, error) {
	var out Request
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		create := id == "" || forceCreate
		var old Request
		if !create {
			var e error
			old, e = scanRequest(tx.QueryRowContext(ctx, "SELECT "+requestColumns+" FROM api_requests WHERE workspace_id=? AND id=?", wid, id))
			if e != nil {
				return repoError("api request", e)
			}
		} else if id == "" {
			id = core.NewID()
		}
		if in.CollectionID != nil && (old.CollectionID == nil || *old.CollectionID != *in.CollectionID) {
			var foreign string
			if e := tx.QueryRowContext(ctx, "SELECT workspace_id FROM api_collections WHERE id=?", *in.CollectionID).Scan(&foreign); e != nil || foreign != wid {
				return invalid("collection_id is not a collection of this workspace")
			}
		}
		if in.BodyMode == "" {
			in.BodyMode = "none"
		}
		if !create {
			if in.Auth == nil {
				in.Auth = old.Auth
				in.valueOrder.auth = old.valueOrder.auth
			}
			if in.Extras == nil {
				in.Extras = old.Extras
			}
		}
		if err := ValidateExtras(in.Extras); err != nil {
			return err
		}
		var extras any
		if in.Extras != nil {
			extras = jsonText(in.Extras)
		}
		now := chronotime.Now().RFC3339()
		if create {
			var position int64
			if e := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM api_requests WHERE workspace_id=? AND collection_id IS ?", wid, in.CollectionID).Scan(&position); e != nil {
				return e
			}
			_, e := tx.ExecContext(ctx, "INSERT INTO api_requests("+requestColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", id, wid, in.CollectionID, in.Name, in.Method, in.URL, requestValueText(in.Headers, in.valueOrder.headers), requestValueText(in.Query, in.valueOrder.query), in.BodyMode, in.Body, requestValueText(in.Auth, in.valueOrder.auth), in.SSHConnectionID, extras, position, now, now)
			if e != nil {
				return repoError("create api request", e)
			}
		} else {
			_, e := tx.ExecContext(ctx, "UPDATE api_requests SET collection_id=?,name=?,method=?,url=?,headers_json=?,query_json=?,body_mode=?,body=?,auth_json=?,ssh_connection_id=?,extras_json=?,updated_at=? WHERE workspace_id=? AND id=?", in.CollectionID, in.Name, in.Method, in.URL, requestValueText(in.Headers, in.valueOrder.headers), requestValueText(in.Query, in.valueOrder.query), in.BodyMode, in.Body, requestValueText(in.Auth, in.valueOrder.auth), in.SSHConnectionID, extras, now, wid, id)
			if e != nil {
				return repoError("update api request", e)
			}
		}
		var e error
		out, e = scanRequest(tx.QueryRowContext(ctx, "SELECT "+requestColumns+" FROM api_requests WHERE id=?", id))
		return e
	})
	return out, e
}
func (r *Repository) ListRequestSummaries(ctx context.Context, wid string, collection *string) ([]OverviewRequest, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT id,name,method,url,collection_id,COALESCE(CASE WHEN json_valid(auth_json) THEN json_extract(auth_json,'$.type') END,'none'),ssh_connection_id IS NOT NULL,(CASE WHEN json_valid(extras_json) THEN json_type(extras_json,'$.agent') END) IS 'object',updated_at,position FROM api_requests WHERE workspace_id=? AND (? IS NULL OR collection_id=?) ORDER BY position,name`, wid, collection, collection)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []OverviewRequest{}
	for rows.Next() {
		var q OverviewRequest
		var updated string
		if e := rows.Scan(&q.ID, &q.Name, &q.Method, &q.URL, &q.CollectionID, &q.AuthType, &q.HasSSH, &q.AgentAuthored, &updated, &q.Position); e != nil {
			return nil, e
		}
		if q.UpdatedAt, e = chronotime.ParseRFC3339(updated); e != nil {
			return nil, e
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func ValidateExtras(value any) error {
	if value == nil {
		return nil
	}
	if _, ok := value.(map[string]any); !ok {
		return invalid("extras must be a JSON object")
	}
	if len(jsonText(value)) > 256*1024 {
		return invalid("extras exceeds 256 KiB")
	}
	return nil
}
