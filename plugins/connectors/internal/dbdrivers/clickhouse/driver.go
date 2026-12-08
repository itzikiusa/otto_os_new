// Package clickhouse implements both source ClickHouse transports. Native and
// HTTP share lifecycle, source result budgets and the complete Driver boundary.
package clickhouse

import (
	"context"
	"errors"
	"reflect"
	"time"

	ch "github.com/ClickHouse/ch-go"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/defaults"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	dbformat "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/format"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

type Driver struct {
	defaults.Base
	connections *connections
	catalog     catalogue
	intel       intelligence
	execute     execution
	stream      streaming
}

var _ model.Driver = (*Driver)(nil)

func New(parser sqlast.Parser) (*Driver, error) {
	if parser == nil || (reflect.ValueOf(parser).Kind() == reflect.Pointer && reflect.ValueOf(parser).IsNil()) {
		return nil, errors.New("clickhouse: SQL syntax parser is required")
	}
	return driverWithConnections(newConnections(parser))
}
func driverWithConnections(connections *connections) (*Driver, error) {
	driver := &Driver{connections: connections}
	driver.catalog = catalogue{queries: connections}
	driver.intel = intelligence{queries: connections, cache: completion.NewCache()}
	driver.execute = execution{queries: connections, parser: connections.parser, connections: connections}
	driver.stream = streaming{connections: connections, parser: connections.parser}
	base, e := defaults.New(driver, defaults.Options{WriteBuffered: exporter.WriteBuffered, ExportToPath: exporter.ExportToPath, AssembleCompletion: completion.AssembleDefault})
	if e != nil {
		return nil, e
	}
	driver.Base = base
	return driver, nil
}
func upstream(e error) error {
	if e == nil {
		return nil
	}
	var existing core.Error
	if errors.As(e, &existing) {
		return e
	}
	if exception, ok := ch.AsException(e); ok {
		return core.Error{Kind: core.Upstream, Detail: dbformat.CHServerException(int32(exception.Code), exception.Name, exception.Message)}
	}
	return core.Error{Kind: core.Upstream, Detail: e.Error()}
}
func (*Driver) Engine() model.Engine { return model.Clickhouse }
func (*Driver) Capabilities() model.Capabilities {
	return model.Capabilities{Engine: model.Clickhouse, SQL: true, Joins: true, MultiStatement: true, Cancel: true, Explain: true, DefaultPort: 8123, SchemaLevels: []string{"Database", "Table", "Column"}, QueryLanguage: "sql"}
}
func (d *Driver) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	return d.catalog.Test(ctx, cfg)
}
func (d *Driver) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	nodes, _, err := d.SchemaRootWithVersion(ctx, cfg)
	return nodes, err
}
func (d *Driver) SchemaRootWithVersion(ctx context.Context, cfg model.Config) ([]model.SchemaNode, *string, error) {
	nodes, version, err := d.catalog.SchemaRootWithVersion(ctx, cfg)
	return nodes, version, upstream(err)
}
func (d *Driver) SchemaChildren(ctx context.Context, cfg model.Config, path model.NodePath, filter *string) ([]model.SchemaNode, error) {
	v, e := d.catalog.SchemaChildren(ctx, cfg, path, filter)
	return v, upstream(e)
}
func (d *Driver) SearchObjects(ctx context.Context, cfg model.Config, request model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	v, e := d.catalog.SearchObjects(ctx, cfg, request)
	return v, upstream(e)
}
func (d *Driver) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	v, e := d.catalog.ObjectDetail(ctx, cfg, path)
	return v, upstream(e)
}
func (d *Driver) Run(ctx context.Context, cfg model.Config, request model.QueryRequest) (model.QueryResult, error) {
	return d.RunTracked(ctx, cfg, request, &model.CancelToken{})
}
func (d *Driver) RunTracked(ctx context.Context, cfg model.Config, request model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	v, e := d.execute.RunTracked(ctx, cfg, request, token)
	return v, upstream(e)
}
func (d *Driver) Cancel(ctx context.Context, cfg model.Config, handle model.QueryHandle) error {
	return upstream(d.execute.Cancel(ctx, cfg, handle))
}
func (d *Driver) Close(_ context.Context, key string) {
	d.connections.close(key)
	d.intel.cache.Invalidate(key)
}
func (d *Driver) Detach(key string) model.Driver {
	captured, e := driverWithConnections(d.connections.detach(key))
	if e != nil {
		panic(e)
	}
	d.intel.cache.Invalidate(key)
	return captured
}
func (d *Driver) EvictIdle(_ context.Context, idle time.Duration) int {
	d.intel.cache.Sweep()
	return d.connections.evict(idle)
}
func (d *Driver) SchemaGraphBulk(ctx context.Context, cfg model.Config, schema string, maximum int) (*model.SchemaGraph, error) {
	v, e := d.catalog.SchemaGraphBulk(ctx, cfg, schema, maximum)
	return v, upstream(e)
}
func (d *Driver) QueryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	v, e := d.intel.QueryPlan(ctx, cfg, statement, node)
	return v, upstream(e)
}
func (d *Driver) Completion(ctx context.Context, cfg model.Config, request model.CompletionContext) (model.CompletionResponse, error) {
	v, e := d.intel.Completion(ctx, cfg, request)
	return v, upstream(e)
}

// CompletionSnapshot loads the catalog for the host's scoped completion cache.
func (d *Driver) CompletionSnapshot(ctx context.Context, cfg model.Config, schema string) (*model.SchemaSnapshot, error) {
	snapshot, err := d.intel.buildSnapshot(ctx, cfg, schema)
	return snapshot, upstream(err)
}
func (d *Driver) InvalidateCompletionCache(ctx context.Context, cfg model.Config) {
	d.intel.InvalidateCompletionCache(ctx, cfg)
}
func (d *Driver) CachedCompletionSnapshot(cfg model.Config, scope string) *model.SchemaSnapshot {
	return d.intel.CachedCompletionSnapshot(cfg, scope)
}
func (d *Driver) AssembleCompletion(snapshot *model.SchemaSnapshot, request model.CompletionContext) []model.CompletionItem {
	return d.intel.AssembleCompletion(snapshot, request)
}
func (d *Driver) ExportToWriter(ctx context.Context, cfg model.Config, sql string, node *string, format model.ExportFormat, maximum *uint64, writer model.ExportWriter) (model.ExportCounts, error) {
	v, e := d.stream.ExportToWriter(ctx, cfg, sql, node, format, maximum, writer)
	return v, upstream(e)
}
