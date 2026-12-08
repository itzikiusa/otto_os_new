package k8s

import (
	"context"
	"database/sql"
	"encoding/json"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type PodAction struct {
	ID           string            `json:"id"`
	ClusterID    string            `json:"cluster_id"`
	Namespace    string            `json:"namespace"`
	WorkloadKind string            `json:"workload_kind"`
	Workload     string            `json:"workload"`
	Name         string            `json:"name"`
	Method       string            `json:"method"`
	Port         uint16            `json:"port"`
	Path         string            `json:"path"`
	Headers      map[string]string `json:"headers"`
	BodyTemplate *string           `json:"body_template"`
	CreatedBy    *string           `json:"created_by"`
	UpdatedAt    string            `json:"updated_at"`
}
type UpsertPodAction struct {
	ID                                                         *string
	ClusterID, Namespace, WorkloadKind, Workload, Name, Method string
	Port                                                       uint16
	Path                                                       string
	Headers                                                    map[string]string
	BodyTemplate, CreatedBy                                    *string
}
type PodActionFilter struct{ Namespace, WorkloadKind, Workload *string }
type PodActionsRepo struct{ store *state.Store }

func NewPodActionsRepo(store *state.Store) *PodActionsRepo { return &PodActionsRepo{store} }

const podActionColumns = "id,cluster_id,namespace,workload_kind,workload,name,method,port,path,headers_json,body_template,created_by,updated_at"

func scanPodAction(row scanner, label string) (PodAction, error) {
	var a PodAction
	var port int64
	var headers string
	if e := row.Scan(&a.ID, &a.ClusterID, &a.Namespace, &a.WorkloadKind, &a.Workload, &a.Name, &a.Method, &port, &a.Path, &headers, &a.BodyTemplate, &a.CreatedBy, &a.UpdatedAt); e != nil {
		return a, dbError(label, e)
	}
	if port >= 0 && port <= 65535 {
		a.Port = uint16(port)
	}
	parsed, e := serdejson.ParseStringMap([]byte(headers))
	if e != nil {
		parsed = map[string]string{}
	}
	a.Headers = parsed
	return a, nil
}
func (r *PodActionsRepo) Get(ctx context.Context, cluster, id string) (PodAction, error) {
	return scanPodAction(r.store.Reader.QueryRowContext(ctx, "SELECT "+podActionColumns+" FROM k8s_pod_actions WHERE cluster_id=? AND id=?", cluster, id), "k8s pod action")
}
func (r *PodActionsRepo) List(ctx context.Context, cluster string, f PodActionFilter) ([]PodAction, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+podActionColumns+" FROM k8s_pod_actions WHERE cluster_id=? AND (? IS NULL OR namespace=?) AND (? IS NULL OR workload_kind=?) AND (? IS NULL OR workload=?) ORDER BY workload,name COLLATE NOCASE,id", cluster, f.Namespace, f.Namespace, f.WorkloadKind, f.WorkloadKind, f.Workload, f.Workload)
	if e != nil {
		return nil, dbError("list k8s pod actions", e)
	}
	defer rows.Close()
	out := []PodAction{}
	for rows.Next() {
		a, e := scanPodAction(rows, "list k8s pod actions")
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, dbError("list k8s pod actions", rows.Err())
}
func (r *PodActionsRepo) Upsert(ctx context.Context, a UpsertPodAction) (PodAction, error) {
	id := core.NewID()
	if a.ID != nil {
		id = *a.ID
	}
	headers := a.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	raw, _ := json.Marshal(headers)
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO k8s_pod_actions(id,cluster_id,namespace,workload_kind,workload,name,method,port,path,headers_json,body_template,created_by,updated_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET namespace=excluded.namespace,workload_kind=excluded.workload_kind,workload=excluded.workload,name=excluded.name,method=excluded.method,port=excluded.port,path=excluded.path,headers_json=excluded.headers_json,body_template=excluded.body_template,updated_at=excluded.updated_at WHERE k8s_pod_actions.cluster_id=excluded.cluster_id`, id, a.ClusterID, a.Namespace, a.WorkloadKind, a.Workload, a.Name, a.Method, a.Port, a.Path, string(raw), a.BodyTemplate, a.CreatedBy, chronotime.Now().RFC3339())
		return dbError("save k8s pod action", e)
	})
	if e != nil {
		return PodAction{}, e
	}
	return r.Get(ctx, a.ClusterID, id)
}
func (r *PodActionsRepo) Delete(ctx context.Context, cluster, id string) (bool, error) {
	var removed bool
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, "DELETE FROM k8s_pod_actions WHERE cluster_id=? AND id=?", cluster, id)
		if e != nil {
			return dbError("delete k8s pod action", e)
		}
		n, e := result.RowsAffected()
		removed = n > 0
		return dbError("delete k8s pod action", e)
	})
	return removed, e
}
