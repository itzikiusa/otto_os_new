package defaults_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"otto/internal/dbdrivers/defaults"
	"otto/internal/dbdrivers/model"
	"reflect"
	"strings"
	"testing"
	"time"
)

type owner struct {
	defaults.Base
	last     model.QueryRequest
	rows     int
	children int
}

func (*owner) Engine() model.Engine             { return model.Redis }
func (*owner) Capabilities() model.Capabilities { return model.Capabilities{Engine: model.Redis} }
func (*owner) Test(context.Context, model.Config) (model.TestResult, error) {
	return model.TestResult{}, nil
}
func (*owner) SchemaRoot(context.Context, model.Config) ([]model.SchemaNode, error) {
	return []model.SchemaNode{}, nil
}
func (o *owner) SchemaChildren(context.Context, model.Config, model.NodePath, *string) ([]model.SchemaNode, error) {
	o.children++
	return []model.SchemaNode{{ID: "fixture"}}, nil
}
func (*owner) ObjectDetail(context.Context, model.Config, model.NodePath) (model.ObjectDetail, error) {
	return model.NewObjectDetail("fixture", model.NodeKey), nil
}
func (o *owner) Run(_ context.Context, _ model.Config, q model.QueryRequest) (model.QueryResult, error) {
	o.last = q
	r := model.EmptyResult()
	r.Rows = make([][]any, o.rows)
	return r, nil
}
func (*owner) Completion(context.Context, model.Config, model.CompletionContext) (model.CompletionResponse, error) {
	return model.CompletionResponse{Items: []model.CompletionItem{}}, nil
}

type writer struct {
	bytes.Buffer
	closed bool
	fail   error
}

func (*writer) Pace(context.Context) error { return nil }
func (w *writer) Close() error             { w.closed = true; return w.fail }
func setup(t *testing.T) *owner {
	t.Helper()
	o := &owner{}
	b, e := defaults.New(o, defaults.Options{WriteBuffered: func(_ context.Context, w model.ExportWriter, _ model.ExportFormat, r model.QueryResult) (model.ExportCounts, error) {
		_, e := w.Write([]byte("fixture"))
		return model.ExportCounts{Rows: uint64(len(r.Rows)), Bytes: 7}, e
	}, ExportToPath: func(context.Context, model.Driver, model.Config, string, *string, model.ExportFormat, *uint64, string) (model.ExportCounts, error) {
		return model.ExportCounts{Rows: 8}, nil
	}, AssembleCompletion: func(*model.SchemaSnapshot, model.CompletionContext) []model.CompletionItem {
		return []model.CompletionItem{{Label: "real assembly callback"}}
	}})
	if e != nil {
		t.Fatal(e)
	}
	o.Base = b
	return o
}
func TestOnlySourceDefaultsNotRequiredMethodStubs(t *testing.T) {
	if reflect.TypeOf(defaults.Base{}).Implements(reflect.TypeOf((*model.Driver)(nil)).Elem()) {
		t.Fatal("Base implemented source abstract operations")
	}
	if _, e := defaults.New(nil, defaults.Options{}); e == nil {
		t.Fatal("missing dependencies accepted")
	}
	o := setup(t)
	ctx := context.Background()
	cfg := model.Config{}
	if _, e := o.NativeGrants(ctx, cfg); e == nil || !strings.Contains(e.Error(), "native_scope_required") {
		t.Fatal(e)
	}
	if _, e := o.QueryPlan(ctx, cfg, "select1", nil); e == nil || !strings.Contains(e.Error(), "explain not supported") {
		t.Fatal(e)
	}
	if _, _, e := o.ImportRows(ctx, cfg, "t", nil, nil, 1, nil); e == nil {
		t.Fatal("unsupported import success")
	}
	r, e := o.SearchObjects(ctx, cfg, model.ObjectSearchReq{})
	if e != nil || r.Supported || r.Hits == nil {
		t.Fatal(r, e)
	}
	if e = o.Cancel(ctx, cfg, model.QueryHandle{}); e != nil || o.Detach("x") != nil || o.EvictIdle(ctx, time.Second) != 0 {
		t.Fatal(e)
	}
	if _, e = o.SchemaChildrenWithCounts(ctx, cfg, model.NodePath{}, nil, true); e != nil || o.children != 1 {
		t.Fatal(e)
	}
	if d, e := o.ObjectDetailWithOpts(ctx, cfg, model.NodePath{}, true); e != nil || d.Name != "fixture" {
		t.Fatal(d, e)
	}
	if _, e = o.RunTracked(ctx, cfg, model.QueryRequest{Statement: "fixture"}, &model.CancelToken{}); e != nil || o.last.Statement != "fixture" {
		t.Fatal(e)
	}
	if got := o.AssembleCompletion(nil, model.CompletionContext{}); len(got) != 1 {
		t.Fatal(got)
	}
}
func TestBufferedFallbackRefusesUncappedOverflowAndFinishesWriter(t *testing.T) {
	o := setup(t)
	w := &writer{}
	r, e := o.ExportToWriter(context.Background(), model.Config{}, "fixture", nil, model.CSV, nil, w)
	if e != nil || r.Bytes != 7 || !w.closed || o.last.MaxRows == nil || *o.last.MaxRows != 100001 {
		t.Fatal(r, e, o.last)
	}
	o.rows = 100001
	w = &writer{}
	if _, e = o.ExportToWriter(context.Background(), model.Config{}, "fixture", nil, model.CSV, nil, w); e == nil || !strings.Contains(e.Error(), "export too large") || w.Len() != 0 {
		t.Fatal(e)
	}
	o.rows = 1
	w = &writer{fail: errors.New("fixture close failure")}
	if _, e = o.ExportToWriter(context.Background(), model.Config{}, "fixture", nil, model.CSV, nil, w); e == nil || !strings.Contains(e.Error(), "write export file") {
		t.Fatal(e)
	}
}

func TestBufferedFallbackAnnouncesCappedBuffering(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	o := setup(t)
	if _, e := o.ExportToWriter(context.Background(), model.Config{}, "fixture", nil, model.CSV, nil, &writer{}); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(logs.String(), "buffering the result in memory") || !strings.Contains(logs.String(), "100000") || !strings.Contains(logs.String(), "engine=redis") {
		t.Fatal("source buffering warning absent", logs.String())
	}
}
