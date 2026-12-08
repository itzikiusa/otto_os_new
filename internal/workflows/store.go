package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
)

// Store borrows the migrated application database. It never owns DB shutdown.
type Store struct {
	db   *state.Store
	memo projectionMemo
}

func NewStore(db *state.Store) *Store { return &Store{db: db} }

type rowScanner interface{ Scan(...any) error }

func dbError(op string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: op}
	}
	return core.Error{Kind: core.Internal, Detail: op + ": " + e.Error()}
}
func conflict(s string) error    { return core.Error{Kind: core.Conflict, Detail: s} }
func invalid(s string) error     { return core.Error{Kind: core.Invalid, Detail: s} }
func wire(v any) (string, error) { b, e := orderedjson.Marshal(v); return string(b), e }
func valueWire(v json.RawMessage) (string, error) {
	if len(v) == 0 {
		return "null", nil
	}
	n, e := orderedjson.Decode(v)
	if e != nil {
		return "", e
	}
	return wire(n)
}

const workflowColumns = "id,workspace_id,name,description,instructions,graph_json,created_by,created_at,updated_at,version,on_restart"

func scanWorkflow(row rowScanner) (v Workflow, e error) {
	var graph, created, updated string
	e = row.Scan(&v.ID, &v.WorkspaceID, &v.Name, &v.Description, &v.Instructions, &graph, &v.CreatedBy, &created, &updated, &v.Version, &v.OnRestart)
	if e != nil {
		return v, e
	}
	g, pe := ParseGraph([]byte(graph))
	if pe != nil {
		return v, core.Error{Kind: core.Internal, Detail: "bad workflow graph: " + pe.Plain()}
	}
	v.Graph = g
	v.CreatedAt, e = chronotime.ParseRFC3339(created)
	if e == nil {
		v.UpdatedAt, e = chronotime.ParseRFC3339(updated)
	}
	return
}
func (s *Store) Get(ctx context.Context, id string) (Workflow, error) {
	v, e := scanWorkflow(s.db.Reader.QueryRowContext(ctx, "SELECT "+workflowColumns+" FROM workflows WHERE id=?", id))
	return v, dbError("workflow "+id, e)
}
func (s *Store) List(ctx context.Context, workspace string) ([]Workflow, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT "+workflowColumns+" FROM workflows WHERE workspace_id=? ORDER BY updated_at DESC", workspace)
	if e != nil {
		return nil, dbError("list workflows", e)
	}
	defer rows.Close()
	out := []Workflow{}
	for rows.Next() {
		v, e := scanWorkflow(rows)
		if e != nil {
			return nil, dbError("list workflows", e)
		}
		out = append(out, v)
	}
	return out, dbError("list workflows", rows.Err())
}
func (s *Store) FindByName(ctx context.Context, name, workspace string) (*Workflow, error) {
	v, e := scanWorkflow(s.db.Reader.QueryRowContext(ctx, "SELECT "+workflowColumns+" FROM workflows WHERE name=? COLLATE NOCASE AND workspace_id=? LIMIT 1", name, workspace))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return &v, dbError("find workflow by name", e)
}
func snapshotLive(ctx context.Context, tx *sql.Tx, id, note string, actor *string, labels *SnapshotLabels) error {
	var name, desc *string
	if labels != nil {
		name = &labels.Name
		desc = &labels.Description
	}
	_, e := tx.ExecContext(ctx, `INSERT INTO workflow_versions(id,workflow_id,version,name,description,instructions,graph_json,note,on_restart,created_by,created_at) SELECT ?,id,version,COALESCE(?,name),COALESCE(?,description),instructions,graph_json,?,on_restart,COALESCE(?,created_by),? FROM workflows WHERE id=?`, core.NewID(), name, desc, note, actor, chronotime.Now().RFC3339(), id)
	return e
}
func (s *Store) Create(ctx context.Context, workspace, name, description, instructions string, graph Graph, createdBy string) (v Workflow, e error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	g, e := wire(graph)
	if e != nil {
		return v, e
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO workflows(id,workspace_id,name,description,instructions,graph_json,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, id, workspace, name, description, instructions, g, createdBy, now, now)
		if e != nil {
			return e
		}
		if e = snapshotLive(ctx, tx, id, "initial", &createdBy, nil); e != nil {
			return e
		}
		v, e = scanWorkflow(tx.QueryRowContext(ctx, "SELECT "+workflowColumns+" FROM workflows WHERE id=?", id))
		return e
	})
	return v, dbError("create workflow", e)
}

type SnapshotLabels struct{ Name, Description string }
type PublishPatch struct {
	Name, Description, Instructions *string
	Graph                           *Graph
	OnRestart                       *string
	ExpectedVersion                 *int64
	Note                            string
	Actor                           *string
	SnapshotLabels                  *SnapshotLabels
}

func (s *Store) Publish(ctx context.Context, id string, p PublishPatch) (v Workflow, e error) {
	var graph *string
	if p.Graph != nil {
		g, err := wire(*p.Graph)
		if err != nil {
			return v, err
		}
		graph = &g
	}
	versioned := p.Instructions != nil || p.Graph != nil || p.OnRestart != nil
	delta := 0
	if versioned {
		delta = 1
	}
	e = s.db.WithWrite(ctx, func(tx *sql.Tx) error {
		var e error
		v, e = scanWorkflow(tx.QueryRowContext(ctx, `UPDATE workflows SET name=COALESCE(?,name),description=COALESCE(?,description),instructions=COALESCE(?,instructions),graph_json=COALESCE(?,graph_json),on_restart=COALESCE(?,on_restart),version=version+?,updated_at=?
			WHERE id=? AND (? IS NULL OR version=?) RETURNING `+workflowColumns,
			p.Name, p.Description, p.Instructions, graph, p.OnRestart, delta, chronotime.Now().RFC3339(),
			id, p.ExpectedVersion, p.ExpectedVersion))
		if p.ExpectedVersion != nil && errors.Is(e, sql.ErrNoRows) {
			var current int64
			if err := tx.QueryRowContext(ctx, "SELECT version FROM workflows WHERE id=?", id).Scan(&current); err != nil {
				return err
			}
			return conflict(fmt.Sprintf("workflow changed elsewhere (now version %d)", current))
		}
		if e != nil {
			return e
		}
		if versioned {
			return snapshotLive(ctx, tx, id, p.Note, p.Actor, p.SnapshotLabels)
		}
		return nil
	})
	return v, dbError("publish workflow", e)
}

const versionColumns = "id,workflow_id,version,name,description,instructions,graph_json,note,on_restart,created_by,created_at"

func scanVersion(row rowScanner) (v WorkflowVersion, e error) {
	var graph, created string
	e = row.Scan(&v.ID, &v.WorkflowID, &v.Version, &v.Name, &v.Description, &v.Instructions, &graph, &v.Note, &v.OnRestart, &v.CreatedBy, &created)
	if e != nil {
		return
	}
	g, pe := ParseGraph([]byte(graph))
	v.Graph = g
	if pe != nil {
		return v, core.Error{Kind: core.Internal, Detail: "bad workflow graph: " + pe.Plain()}
	}
	v.CreatedAt, e = chronotime.ParseRFC3339(created)
	return
}
func (s *Store) ListVersions(ctx context.Context, id string) ([]WorkflowVersion, error) {
	rows, e := s.db.Reader.QueryContext(ctx, "SELECT "+versionColumns+" FROM workflow_versions WHERE workflow_id=? ORDER BY version DESC", id)
	if e != nil {
		return nil, dbError("list workflow versions", e)
	}
	defer rows.Close()
	out := []WorkflowVersion{}
	for rows.Next() {
		v, e := scanVersion(rows)
		if e != nil {
			return nil, dbError("list workflow versions", e)
		}
		out = append(out, v)
	}
	return out, dbError("list workflow versions", rows.Err())
}
func (s *Store) GetVersion(ctx context.Context, id string, version int64) (*WorkflowVersion, error) {
	v, e := scanVersion(s.db.Reader.QueryRowContext(ctx, "SELECT "+versionColumns+" FROM workflow_versions WHERE workflow_id=? AND version=?", id, version))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	return &v, dbError("workflow version", e)
}
func (s *Store) DefinitionForRun(ctx context.Context, r WorkflowRun) (Workflow, error) {
	wf, e := s.Get(ctx, r.WorkflowID)
	if e != nil {
		return wf, e
	}
	if r.WorkflowVersion == nil {
		return wf, nil
	}
	v, e := s.GetVersion(ctx, r.WorkflowID, *r.WorkflowVersion)
	if e != nil {
		return wf, e
	}
	if v == nil {
		return wf, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("workflow version %d for run %s is missing", *r.WorkflowVersion, r.ID)}
	}
	wf.Name = v.Name
	wf.Description = v.Description
	wf.Instructions = v.Instructions
	wf.Graph = v.Graph
	wf.Version = v.Version
	wf.OnRestart = v.OnRestart
	return wf, nil
}
