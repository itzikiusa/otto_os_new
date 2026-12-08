// Package mysql implements the native MySQL/MariaDB Database Explorer engine.
package mysql

import (
	"context"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/completion"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/defaults"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"time"
)

type Driver struct {
	defaults.Base
	pools       *poolManager
	catalog     *catalog
	completions *completion.Cache
	parser      sqlast.Parser
}

var _ model.Driver = (*Driver)(nil)

// New requires the pinned parser boundary: row paging, WITH classification and
// LOCAL INFILE recognition never silently fall back to a different SQL lexer.
func New(parser sqlast.Parser) (*Driver, error) {
	if parser == nil {
		return nil, errors.New("MySQL driver requires the pinned SQL parser")
	}
	pools := newPoolManager()
	d := &Driver{pools: pools, catalog: newCatalog(pools), completions: completion.NewCache(), parser: parser}
	base, e := defaults.New(d, defaults.Options{WriteBuffered: exporter.WriteBuffered, ExportToPath: exporter.ExportToPath, AssembleCompletion: assembleCompletion})
	if e != nil {
		return nil, e
	}
	d.Base = base
	return d, nil
}
func (*Driver) Engine() model.Engine { return model.Mysql }
func (*Driver) Capabilities() model.Capabilities {
	return model.Capabilities{Engine: model.Mysql, SQL: true, Joins: true, MultiStatement: true, Cancel: true, Explain: true, DefaultPort: 3306, SchemaLevels: []string{"Database", "Table", "Column"}, QueryLanguage: "sql"}
}
func (d *Driver) Test(ctx context.Context, cfg model.Config) (model.TestResult, error) {
	return d.pools.Test(ctx, cfg)
}
func (d *Driver) NativeGrants(ctx context.Context, cfg model.Config) ([]model.NativeGrant, error) {
	return d.catalog.nativeGrants(ctx, cfg)
}
func (d *Driver) SchemaRoot(ctx context.Context, cfg model.Config) ([]model.SchemaNode, error) {
	nodes, _, err := d.SchemaRootWithVersion(ctx, cfg)
	return nodes, err
}
func (d *Driver) SchemaRootWithVersion(ctx context.Context, cfg model.Config) ([]model.SchemaNode, *string, error) {
	return d.catalog.schemaRoot(ctx, cfg)
}
func (d *Driver) SchemaChildren(ctx context.Context, cfg model.Config, path model.NodePath, filter *string) ([]model.SchemaNode, error) {
	return d.catalog.schemaChildren(ctx, cfg, path, filter, false)
}
func (d *Driver) SchemaChildrenWithCounts(ctx context.Context, cfg model.Config, path model.NodePath, filter *string, counts bool) ([]model.SchemaNode, error) {
	return d.catalog.schemaChildren(ctx, cfg, path, filter, counts)
}
func (d *Driver) SearchObjects(ctx context.Context, cfg model.Config, req model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	return d.catalog.searchObjects(ctx, cfg, req)
}
func (d *Driver) ObjectDetail(ctx context.Context, cfg model.Config, path model.NodePath) (model.ObjectDetail, error) {
	return d.catalog.objectDetail(ctx, cfg, path, false)
}
func (d *Driver) ObjectDetailWithOpts(ctx context.Context, cfg model.Config, path model.NodePath, approx bool) (model.ObjectDetail, error) {
	return d.catalog.objectDetail(ctx, cfg, path, approx)
}
func (d *Driver) Run(ctx context.Context, cfg model.Config, req model.QueryRequest) (model.QueryResult, error) {
	return d.RunTracked(ctx, cfg, req, &model.CancelToken{})
}
func (d *Driver) RunTracked(ctx context.Context, cfg model.Config, req model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	return d.pools.runTracked(ctx, d.parser, cfg, req, token)
}
func (d *Driver) Cancel(ctx context.Context, cfg model.Config, h model.QueryHandle) error {
	return d.pools.cancel(ctx, cfg, h)
}
func (d *Driver) QueryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	plan, err := d.catalog.queryPlan(ctx, cfg, statement, node, false)
	if err != nil {
		return model.DBQueryPlan{}, err
	}
	return *plan, nil
}

// InstalledQueryPlan declines MariaDB before EXPLAIN. MariaDB can produce
// a different raw plan when the bundled driver reuses prepared statements.
func (d *Driver) InstalledQueryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (*model.DBQueryPlan, error) {
	return d.catalog.queryPlan(ctx, cfg, statement, node, true)
}
func (d *Driver) SchemaGraphBulk(ctx context.Context, cfg model.Config, schema string, maxTables int) (*model.SchemaGraph, error) {
	return d.catalog.schemaGraphBulk(ctx, cfg, schema, maxTables)
}
func (d *Driver) Close(ctx context.Context, key string) {
	d.pools.Close(ctx, key)
	d.completions.Invalidate(key)
}
func (d *Driver) Detach(key string) model.Driver {
	captured, _ := New(d.parser)
	captured.pools = d.pools.detach(key)
	captured.catalog = newCatalog(captured.pools)
	d.completions.Invalidate(key)
	return captured
}
func (d *Driver) EvictIdle(_ context.Context, idle time.Duration) int {
	d.completions.Sweep()
	return d.pools.evictIdle(idle)
}
func (d *Driver) Completion(ctx context.Context, cfg model.Config, query model.CompletionContext) (model.CompletionResponse, error) {
	db := ""
	if query.Database != nil {
		db = *query.Database
	} else if cfg.Database != nil {
		db = *cfg.Database
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	snap, e := d.completions.SnapshotOrBuild(ctx, cfg.CacheKey(), db, func(ctx context.Context) (*model.SchemaSnapshot, error) {
		return d.catalog.completionSnapshot(ctx, cfg, db)
	})
	if e != nil {
		return model.CompletionResponse{}, e
	}
	return model.CompletionResponse{Items: assembleCompletion(snap, query)}, nil
}
func (d *Driver) InvalidateCompletionCache(_ context.Context, cfg model.Config) {
	d.completions.Invalidate(cfg.CacheKey())
}
func (d *Driver) CachedCompletionSnapshot(cfg model.Config, scope string) *model.SchemaSnapshot {
	return d.completions.GetSnapshot(cfg.CacheKey(), scope)
}
func (d *Driver) AssembleCompletion(snap *model.SchemaSnapshot, ctx model.CompletionContext) []model.CompletionItem {
	return assembleCompletion(snap, ctx)
}
func (d *Driver) ExportToWriter(ctx context.Context, cfg model.Config, statement string, node *string, format model.ExportFormat, maxRows *uint64, w model.ExportWriter) (model.ExportCounts, error) {
	return d.catalog.export(ctx, d.parser, cfg, statement, node, format, maxRows, w)
}
