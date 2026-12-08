package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Metadata exposes PostgreSQL's native catalog operations. The worker does not
// need the statement parser until it owns query execution and cancellation.
type Metadata interface {
	Test(context.Context, model.Config) (model.TestResult, error)
	SchemaRootWithVersion(context.Context, model.Config) ([]model.SchemaNode, *string, error)
	SchemaChildren(context.Context, model.Config, model.NodePath, *string) ([]model.SchemaNode, error)
	SearchObjects(context.Context, model.Config, model.ObjectSearchReq) (model.ObjectSearchResult, error)
	ObjectDetailWithOpts(context.Context, model.Config, model.NodePath, bool) (model.ObjectDetail, error)
	QueryPlan(context.Context, model.Config, string, *string) (model.DBQueryPlan, error)
	SchemaGraphBulk(context.Context, model.Config, string, int) (*model.SchemaGraph, error)
	EvictIdle(context.Context, time.Duration) int
}

// NewMetadata constructs the same pooled driver used by the main PostgreSQL
// backend with a metadata-only method set.
func NewMetadata() Metadata {
	driver := newDriver(nil)
	driver.poolConfig = resolvedPoolConfig
	return driver
}

// NewResolvedDriver enables tracked queries with the verified native SQL parser.
func NewResolvedDriver(parser sqlast.Parser) (*Driver, error) {
	driver, err := New(parser)
	if err != nil {
		return nil, err
	}
	driver.poolConfig = resolvedPoolConfig
	return driver, nil
}

func resolvedPoolConfig(cfg dbconfig.ResolvedConfig) (*pgxpool.Config, error) {
	if cfg.User == nil || *cfg.User == "" || cfg.Database == nil || *cfg.Database == "" || cfg.Password == nil {
		return nil, invalid("PostgreSQL worker requires explicitly resolved credentials")
	}
	return parsePoolConfig(cfg, "sslmode=disable passfile=''")
}

func (d *Driver) catalogRows(ctx context.Context, cfg model.Config, statement string) ([][][]byte, error) {
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	l, err := d.lease(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer l.release()
	results, err := l.simple(ctx, statement)
	if err != nil || len(results) == 0 {
		return nil, err
	}
	return results[0].Rows, cfg.Check()
}

// SchemaRootWithVersion mirrors the source's one-round-trip schema browse.
func (d *Driver) SchemaRootWithVersion(ctx context.Context, cfg model.Config) ([]model.SchemaNode, *string, error) {
	const statement = "SELECT nspname, version() FROM pg_catalog.pg_namespace " +
		"WHERE nspname !~ '^pg_' AND nspname <> 'information_schema' ORDER BY (nspname <> 'public'), nspname"
	rows, err := d.catalogRows(ctx, cfg, statement)
	if err != nil {
		return nil, nil, err
	}
	nodes := make([]model.SchemaNode, 0, len(rows))
	var version *string
	for _, row := range rows {
		if len(row) != 2 || row[0] == nil {
			return nil, nil, upstream(errors.New("invalid PostgreSQL schema catalog row"))
		}
		if version == nil && row[1] != nil {
			serverVersion := string(row[1])
			version = &serverVersion
		}
		name := string(row[0])
		nodes = append(nodes, model.NewSchemaNode("db:"+name, name, model.NodeSchema).Expandable())
	}
	return nodes, version, nil
}
