package brokersrepo

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type BrokerClusterRow struct {
	ID                                                                                              string
	WorkspaceID                                                                                     *string
	Name, BootstrapServers, SecurityProtocol                                                        string
	SASLMechanism, SASLUsername, SecretRef                                                          *string
	TLSSkipVerify                                                                                   bool
	SchemaRegistryURL, SchemaRegistryUsername, SRSecretRef, MetricsURL, Color, SSHConfig, SectionID *string
	Environment                                                                                     string
	ReadOnly                                                                                        bool
	CreatedBy                                                                                       string
	CreatedAt                                                                                       chronotime.Time
}
type NewBrokerCluster struct {
	WorkspaceID                                                                                     *string
	Name, BootstrapServers, SecurityProtocol                                                        string
	SASLMechanism, SASLUsername, SecretRef                                                          *string
	TLSSkipVerify                                                                                   bool
	SchemaRegistryURL, SchemaRegistryUsername, SRSecretRef, MetricsURL, Color, SSHConfig, SectionID *string
	Environment                                                                                     string
	ReadOnly                                                                                        bool
	CreatedBy                                                                                       string
}
type UpdateBrokerCluster struct {
	Name, BootstrapServers, SecurityProtocol                     string
	SASLMechanism, SASLUsername                                  *string
	TLSSkipVerify                                                bool
	SchemaRegistryURL, SchemaRegistryUsername, MetricsURL, Color *string
	SSHConfig, SectionID, SecretRef, SRSecretRef                 **string
	Environment                                                  *string
	ReadOnly                                                     *bool
}
type ClustersRepo struct{ pool *state.Store }
type BrokerClustersRepo = ClustersRepo

func NewClusters(s *state.Store) *ClustersRepo { return &ClustersRepo{pool: s} }

// Explicit names mirror SQLx's named SELECT * mapping, independent of migration
// column order or compatible appended columns.
const clusterColumns = "id, workspace_id, name, bootstrap_servers, security_protocol, sasl_mechanism, sasl_username, secret_ref, tls_skip_verify, schema_registry_url, schema_registry_username, sr_secret_ref, metrics_url, color, ssh_config, section_id, environment, read_only, created_by, created_at"

func readCluster(s scanner, label string) (BrokerClusterRow, error) {
	var a BrokerClusterRow
	var tls, ro int64
	var ts string
	e := s.Scan(&a.ID, &a.WorkspaceID, &a.Name, &a.BootstrapServers, &a.SecurityProtocol, &a.SASLMechanism, &a.SASLUsername, &a.SecretRef, &tls, &a.SchemaRegistryURL, &a.SchemaRegistryUsername, &a.SRSecretRef, &a.MetricsURL, &a.Color, &a.SSHConfig, &a.SectionID, &a.Environment, &ro, &a.CreatedBy, &ts)
	if e != nil {
		return a, dbError(label, e)
	}
	a.TLSSkipVerify = tls != 0
	a.ReadOnly = ro != 0
	a.CreatedAt, e = timestamp(ts)
	return a, e
}
func (r *ClustersRepo) Create(ctx context.Context, a NewBrokerCluster) (BrokerClusterRow, error) {
	id := core.NewID()
	_, e := r.pool.Writer.ExecContext(ctx, "INSERT INTO broker_clusters ("+clusterColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", id, a.WorkspaceID, a.Name, a.BootstrapServers, a.SecurityProtocol, a.SASLMechanism, a.SASLUsername, a.SecretRef, a.TLSSkipVerify, a.SchemaRegistryURL, a.SchemaRegistryUsername, a.SRSecretRef, a.MetricsURL, a.Color, a.SSHConfig, a.SectionID, a.Environment, a.ReadOnly, a.CreatedBy, chronotime.Now().RFC3339())
	if e != nil {
		return BrokerClusterRow{}, dbError("create broker cluster", e)
	}
	return r.Get(ctx, id)
}
func (r *ClustersRepo) Get(ctx context.Context, id string) (BrokerClusterRow, error) {
	return readCluster(r.pool.Reader.QueryRowContext(ctx, "SELECT "+clusterColumns+" FROM broker_clusters WHERE id = ?", id), "broker cluster")
}
func (r *ClustersRepo) ListVisible(ctx context.Context, ws string) ([]BrokerClusterRow, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+clusterColumns+" FROM broker_clusters WHERE workspace_id = ? OR workspace_id IS NULL ORDER BY name", ws)
	if e != nil {
		return nil, dbError("broker clusters", e)
	}
	defer rows.Close()
	out := make([]BrokerClusterRow, 0)
	for rows.Next() {
		a, e := readCluster(rows, "broker clusters")
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("broker clusters", e)
	}
	return out, nil
}
func flatten(v **string) *string {
	if v == nil {
		return nil
	}
	return *v
}
func (r *ClustersRepo) Update(ctx context.Context, id string, a UpdateBrokerCluster) (BrokerClusterRow, error) {
	_, e := r.pool.Writer.ExecContext(ctx, `UPDATE broker_clusters SET
 name = ?, bootstrap_servers = ?, security_protocol = ?,
 sasl_mechanism = ?, sasl_username = ?, tls_skip_verify = ?,
 schema_registry_url = ?, schema_registry_username = ?, metrics_url = ?, color = ?,
 ssh_config = CASE WHEN ? THEN ? ELSE ssh_config END,
 section_id = CASE WHEN ? THEN ? ELSE section_id END,
 secret_ref = CASE WHEN ? THEN ? ELSE secret_ref END,
 sr_secret_ref = CASE WHEN ? THEN ? ELSE sr_secret_ref END,
 environment = COALESCE(?, environment), read_only = COALESCE(?, read_only) WHERE id = ?`, a.Name, a.BootstrapServers, a.SecurityProtocol, a.SASLMechanism, a.SASLUsername, a.TLSSkipVerify, a.SchemaRegistryURL, a.SchemaRegistryUsername, a.MetricsURL, a.Color, a.SSHConfig != nil, flatten(a.SSHConfig), a.SectionID != nil, flatten(a.SectionID), a.SecretRef != nil, flatten(a.SecretRef), a.SRSecretRef != nil, flatten(a.SRSecretRef), a.Environment, a.ReadOnly, id)
	if e != nil {
		return BrokerClusterRow{}, dbError("update broker cluster", e)
	}
	return r.Get(ctx, id)
}
func (r *ClustersRepo) Delete(ctx context.Context, id string) error {
	_, e := r.pool.Writer.ExecContext(ctx, "DELETE FROM broker_clusters WHERE id = ?", id)
	return dbError("delete broker cluster", e)
}
