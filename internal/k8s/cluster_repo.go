package k8s

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type ClustersRepo struct{ store *state.Store }

func NewClustersRepo(store *state.Store) *ClustersRepo { return &ClustersRepo{store} }
func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func timestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", raw, e)}
	}
	return v, nil
}
func jsonValue(raw []byte) (json.RawMessage, error) {
	v, e := serdejson.ParseValue(raw)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	return v, nil
}
func jsonObject(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	return m
}
func paramsWithColor(raw json.RawMessage, color *string) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("null")
	}
	raw, e := jsonValue(raw)
	if e != nil {
		return nil, e
	}
	m := jsonObject(raw)
	if color != nil && strings.TrimSpace(*color) != "" {
		m["color"], _ = json.Marshal(strings.TrimSpace(*color))
	} else {
		delete(m, "color")
	}
	return json.Marshal(m)
}

type scanner interface{ Scan(...any) error }

const clusterColumns = "id,name,source,kubeconfig_path,context_name,default_namespace,aws_account_id,params_json,capabilities_json,environment,created_by,created_at,updated_at,last_used_at"

func scanCluster(row scanner, label string) (Cluster, error) {
	var c Cluster
	var source, params, environment, created, updated string
	var caps, last sql.NullString
	e := row.Scan(&c.ID, &c.Name, &source, &c.KubeconfigPath, &c.ContextName, &c.DefaultNamespace, &c.AWSAccountID, &params, &caps, &environment, &c.CreatedBy, &created, &updated, &last)
	if e != nil {
		return c, dbError(label, e)
	}
	c.Params, e = jsonValue([]byte(params))
	if e != nil {
		return c, e
	}
	m := jsonObject(c.Params)
	if raw, ok := m["color"]; ok {
		var color string
		if json.Unmarshal(raw, &color) == nil && string(raw) != "null" {
			c.Color = &color
		}
	}
	c.KnownNamespaces = []string{}
	var list []json.RawMessage
	if json.Unmarshal(m["known_namespaces"], &list) == nil {
		for _, raw := range list {
			var ns string
			if string(raw) != "null" && json.Unmarshal(raw, &ns) == nil {
				c.KnownNamespaces = append(c.KnownNamespaces, ns)
			}
		}
	}
	if caps.Valid {
		c.Capabilities, e = jsonValue([]byte(caps.String))
		if e != nil {
			return c, e
		}
	}
	var ok bool
	c.Source, ok = ParseClusterSource(source)
	if !ok {
		return c, core.Error{Kind: core.Internal, Detail: "bad k8s cluster source"}
	}
	c.Environment, ok = connectionsrepo.ParseEnvironment(environment)
	if !ok {
		return c, core.Error{Kind: core.Internal, Detail: "bad k8s cluster environment"}
	}
	c.CreatedAt, e = timestamp(created)
	if e != nil {
		return c, e
	}
	c.UpdatedAt, e = timestamp(updated)
	if e != nil {
		return c, e
	}
	if last.Valid {
		v, e := timestamp(last.String)
		if e != nil {
			return c, e
		}
		c.LastUsedAt = &v
	}
	return c, nil
}
func (r *ClustersRepo) write(ctx context.Context, label, query string, args ...any) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, query, args...); return dbError(label, e) })
}
func (r *ClustersRepo) Create(ctx context.Context, c NewCluster) (Cluster, error) {
	now := chronotime.Now().RFC3339()
	params, e := paramsWithColor(c.Params, c.Color)
	if e != nil {
		return Cluster{}, e
	}
	e = r.write(ctx, "create k8s cluster", `INSERT INTO k8s_clusters(id,name,source,kubeconfig_path,context_name,default_namespace,aws_account_id,params_json,environment,created_by,created_at,updated_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, c.ID, strings.TrimSpace(c.Name), string(c.Source), c.KubeconfigPath, c.ContextName, c.DefaultNamespace, c.AWSAccountID, string(params), c.Environment.String(), c.CreatedBy, now, now)
	if e != nil {
		return Cluster{}, e
	}
	return r.Get(ctx, c.ID)
}
func (r *ClustersRepo) Get(ctx context.Context, id string) (Cluster, error) {
	return scanCluster(r.store.Reader.QueryRowContext(ctx, "SELECT "+clusterColumns+" FROM k8s_clusters WHERE id=?", id), "k8s cluster")
}
func (r *ClustersRepo) List(ctx context.Context) ([]Cluster, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+clusterColumns+" FROM k8s_clusters ORDER BY name COLLATE NOCASE,id")
	if e != nil {
		return nil, dbError("list k8s clusters", e)
	}
	defer rows.Close()
	out := []Cluster{}
	for rows.Next() {
		c, e := scanCluster(rows, "list k8s clusters")
		if e != nil {
			slog.Warn("skipping unparseable k8s cluster row", "id", c.ID, "error", e)
			continue
		}
		out = append(out, c)
	}
	return out, dbError("list k8s clusters", rows.Err())
}
func (r *ClustersRepo) Update(ctx context.Context, id string, p ClusterPatch) (Cluster, error) {
	name := p.Name
	if name != nil {
		trim := strings.TrimSpace(*name)
		name = &trim
	}
	merge := map[string]any{}
	if p.Color != nil {
		var color any
		if *p.Color != nil {
			if value := strings.TrimSpace(**p.Color); value != "" {
				color = value
			}
		}
		merge["color"] = color
	}
	if p.KnownNamespaces != nil {
		list := *p.KnownNamespaces
		if list == nil {
			list = []string{}
		}
		merge["known_namespaces"] = list
	}
	raw, _ := json.Marshal(merge)
	var config, namespace *string
	if p.KubeconfigPath != nil {
		config = *p.KubeconfigPath
	}
	if p.DefaultNamespace != nil {
		namespace = *p.DefaultNamespace
	}
	var environment *string
	if p.Environment != nil {
		value := p.Environment.String()
		environment = &value
	}
	e := r.write(ctx, "update k8s cluster", `UPDATE k8s_clusters SET name=COALESCE(?,name),kubeconfig_path=CASE WHEN ? THEN ? ELSE kubeconfig_path END,context_name=COALESCE(?,context_name),default_namespace=CASE WHEN ? THEN ? ELSE default_namespace END,environment=COALESCE(?,environment),params_json=json_patch(CASE WHEN json_valid(params_json) THEN params_json ELSE '{}' END,?),updated_at=? WHERE id=?`, name, p.KubeconfigPath != nil, config, p.ContextName, p.DefaultNamespace != nil, namespace, environment, string(raw), chronotime.Now().RFC3339(), id)
	if e != nil {
		return Cluster{}, e
	}
	return r.Get(ctx, id)
}
func (r *ClustersRepo) SetCapabilities(ctx context.Context, id string, caps json.RawMessage) error {
	if caps == nil {
		caps = json.RawMessage("null")
	}
	normalized, e := jsonValue(caps)
	if e != nil {
		return e
	}
	var compact bytes.Buffer
	_ = json.Compact(&compact, normalized)
	return r.write(ctx, "set k8s capabilities", "UPDATE k8s_clusters SET capabilities_json=? WHERE id=?", compact.String(), id)
}
func (r *ClustersRepo) Touch(ctx context.Context, id string) error {
	return r.write(ctx, "touch k8s cluster", "UPDATE k8s_clusters SET last_used_at=? WHERE id=?", chronotime.Now().RFC3339(), id)
}
func (r *ClustersRepo) Delete(ctx context.Context, id string) (Cluster, error) {
	c, e := r.Get(ctx, id)
	if e != nil {
		return c, e
	}
	e = r.write(ctx, "delete k8s cluster", "DELETE FROM k8s_clusters WHERE id=?", id)
	return c, e
}
