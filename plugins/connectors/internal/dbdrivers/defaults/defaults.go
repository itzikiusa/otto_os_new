// Package defaults implements only the17 actual source Driver trait defaults.
// It deliberately does not implement the eight abstract engine operations.
package defaults

import (
	"context"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"log/slog"
	"reflect"
	"time"
)

type Options struct {
	WriteBuffered      func(context.Context, model.ExportWriter, model.ExportFormat, model.QueryResult) (model.ExportCounts, error)
	ExportToPath       func(context.Context, model.Driver, model.Config, string, *string, model.ExportFormat, *uint64, string) (model.ExportCounts, error)
	AssembleCompletion func(*model.SchemaSnapshot, model.CompletionContext) []model.CompletionItem
}
type Base struct {
	owner   model.Driver
	options Options
}

func New(owner model.Driver, o Options) (Base, error) {
	if owner == nil || (reflect.ValueOf(owner).Kind() == reflect.Pointer && reflect.ValueOf(owner).IsNil()) || o.WriteBuffered == nil || o.ExportToPath == nil || o.AssembleCompletion == nil {
		return Base{}, errors.New("driver defaults require a real owner, buffered formatter, path exporter and completion assembler")
	}
	return Base{owner: owner, options: o}, nil
}
func (Base) NativeGrants(context.Context, model.Config) ([]model.NativeGrant, error) {
	return nil, core.Error{Kind: core.Forbidden, Detail: "native_scope_required: native privilege verification is unsupported for this engine; configure an administrator-provisioned restricted credential profile"}
}
func (b Base) SchemaChildrenWithCounts(ctx context.Context, c model.Config, p model.NodePath, filter *string, _ bool) ([]model.SchemaNode, error) {
	return b.owner.SchemaChildren(ctx, c, p, filter)
}
func (Base) SearchObjects(context.Context, model.Config, model.ObjectSearchReq) (model.ObjectSearchResult, error) {
	return model.ObjectSearchResult{Hits: []model.ObjectHit{}}, nil
}
func (b Base) ObjectDetailWithOpts(ctx context.Context, c model.Config, p model.NodePath, _ bool) (model.ObjectDetail, error) {
	return b.owner.ObjectDetail(ctx, c, p)
}
func (b Base) RunTracked(ctx context.Context, c model.Config, q model.QueryRequest, _ *model.CancelToken) (model.QueryResult, error) {
	return b.owner.Run(ctx, c, q)
}
func (Base) Cancel(context.Context, model.Config, model.QueryHandle) error { return nil }
func (Base) Close(context.Context, string)                                 {}
func (Base) Detach(string) model.Driver                                    { return nil }
func (Base) QueryPlan(context.Context, model.Config, string, *string) (model.DBQueryPlan, error) {
	return model.DBQueryPlan{}, core.Error{Kind: core.Invalid, Detail: "explain not supported"}
}
func (Base) ImportRows(context.Context, model.Config, string, []string, [][]any, int, *string) (uint64, uint64, error) {
	return 0, 0, core.Error{Kind: core.Invalid, Detail: "file import is not supported for this engine"}
}
func (Base) InvalidateCompletionCache(context.Context, model.Config)             {}
func (Base) CachedCompletionSnapshot(model.Config, string) *model.SchemaSnapshot { return nil }
func (b Base) AssembleCompletion(s *model.SchemaSnapshot, c model.CompletionContext) []model.CompletionItem {
	return b.options.AssembleCompletion(s, c)
}
func (b Base) ExportToWriter(ctx context.Context, c model.Config, statement string, node *string, format model.ExportFormat, maxRows *uint64, w model.ExportWriter) (model.ExportCounts, error) {
	slog.WarnContext(ctx, "buffering the result in memory for export; this engine has no streaming export path", "engine", b.owner.Engine(), "row_cap", model.BufferedExportRowCap)
	probe := model.BufferedExportRowCap + 1
	if maxRows != nil && *maxRows <= model.BufferedExportRowCap {
		probe = *maxRows
	}
	r, e := b.owner.Run(ctx, c, model.QueryRequest{Statement: statement, MaxRows: &probe, Node: node})
	if e != nil {
		return model.ExportCounts{}, e
	}
	if uint64(len(r.Rows)) > model.BufferedExportRowCap {
		return model.ExportCounts{}, core.Error{Kind: core.Invalid, Detail: "export too large for this engine's buffered fallback (over 100000 rows) — it has no streaming export path; narrow the query or add an explicit LIMIT"}
	}
	counts, e := b.options.WriteBuffered(ctx, w, format, r)
	if e != nil {
		return model.ExportCounts{}, core.Error{Kind: core.Internal, Detail: "write export file: " + e.Error()}
	}
	if e = w.Close(); e != nil {
		return model.ExportCounts{}, core.Error{Kind: core.Internal, Detail: "write export file: " + e.Error()}
	}
	return counts, nil
}
func (b Base) ExportToPath(ctx context.Context, c model.Config, s string, node *string, f model.ExportFormat, max *uint64, dest string) (model.ExportCounts, error) {
	return b.options.ExportToPath(ctx, b.owner, c, s, node, f, max, dest)
}
func (Base) SchemaGraphBulk(context.Context, model.Config, string, int) (*model.SchemaGraph, error) {
	return nil, nil
}
func (Base) EvictIdle(context.Context, time.Duration) int { return 0 }
