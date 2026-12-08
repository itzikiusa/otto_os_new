package model_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

// This exact25method surface is the engine-workers' frozen dependency contract.
type sourceDriver interface {
	Engine() model.Engine
	Capabilities() model.Capabilities
	Test(context.Context, model.Config) (model.TestResult, error)
	NativeGrants(context.Context, model.Config) ([]model.NativeGrant, error)
	SchemaRoot(context.Context, model.Config) ([]model.SchemaNode, error)
	SchemaChildren(context.Context, model.Config, model.NodePath, *string) ([]model.SchemaNode, error)
	SchemaChildrenWithCounts(context.Context, model.Config, model.NodePath, *string, bool) ([]model.SchemaNode, error)
	SearchObjects(context.Context, model.Config, model.ObjectSearchReq) (model.ObjectSearchResult, error)
	ObjectDetail(context.Context, model.Config, model.NodePath) (model.ObjectDetail, error)
	ObjectDetailWithOpts(context.Context, model.Config, model.NodePath, bool) (model.ObjectDetail, error)
	Run(context.Context, model.Config, model.QueryRequest) (model.QueryResult, error)
	RunTracked(context.Context, model.Config, model.QueryRequest, *model.CancelToken) (model.QueryResult, error)
	Cancel(context.Context, model.Config, model.QueryHandle) error
	Close(context.Context, string)
	Detach(string) model.Driver
	QueryPlan(context.Context, model.Config, string, *string) (model.DBQueryPlan, error)
	ImportRows(context.Context, model.Config, string, []string, [][]any, int, *string) (uint64, uint64, error)
	Completion(context.Context, model.Config, model.CompletionContext) (model.CompletionResponse, error)
	InvalidateCompletionCache(context.Context, model.Config)
	CachedCompletionSnapshot(model.Config, string) *model.SchemaSnapshot
	AssembleCompletion(*model.SchemaSnapshot, model.CompletionContext) []model.CompletionItem
	ExportToWriter(context.Context, model.Config, string, *string, model.ExportFormat, *uint64, model.ExportWriter) (model.ExportCounts, error)
	ExportToPath(context.Context, model.Config, string, *string, model.ExportFormat, *uint64, string) (model.ExportCounts, error)
	SchemaGraphBulk(context.Context, model.Config, string, int) (*model.SchemaGraph, error)
	EvictIdle(context.Context, time.Duration) int
}

var _ sourceDriver = (model.Driver)(nil)
var _ model.Driver = (sourceDriver)(nil)

func TestPathAndScopeSourceCases(t *testing.T) {
	p := model.ParseNodePath("/db:shop//table:orders/column:a:b/")
	if p.ID() != "db:shop/table:orders/column:a:b" || p.Get("column") == nil || *p.Get("column") != "a:b" || p.Child("field", "x").ID() != p.ID()+"/field:x" {
		t.Fatal(p)
	}
	if model.ParseNodePath("bare").ID() != "bare:" {
		t.Fatal("source bare segment")
	}
	for _, tc := range []struct {
		raw, node, child string
		db               *string
		k                *int64
	}{{" db:shop/table:orders ", "shop", "shop", ptr("shop"), nil}, {"kdb:3/key:x", "kdb:3", "3", nil, ptr(int64(3))}, {"kdb:abc", "db:kdb:abc", "kdb:abc", ptr("kdb:abc"), nil}, {"db3", "db3", "db3", ptr("db3"), ptr(int64(3))}, {"db", "db", "db", ptr("db"), nil}, {"named:one/two", "named:one/two", "named:one/two", ptr("named:one/two"), nil}} {
		s := model.ParseScope(&tc.raw)
		if s == nil || s.Node() != tc.node || s.Child() != tc.child || !same(s.Database(), tc.db) || !same(s.Keyspace(), tc.k) {
			t.Fatal(tc, s)
		}
	}
	for _, raw := range []string{"", " ", "db:", "kdb:/key:x"} {
		if model.ParseScope(&raw) != nil {
			t.Fatal(raw)
		}
	}
}
func ptr[T any](v T) *T { return &v }
func same[T comparable](a, b *T) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}
func TestSourceEmptyJSONAndRequestSerde(t *testing.T) {
	b, e := json.Marshal(model.EmptyResult())
	if e != nil || string(b) != `{"columns":[],"rows":[],"stats":{"duration_ms":0,"row_count":0},"truncated":false}` {
		t.Fatal(string(b), e)
	}
	var q model.QueryRequest
	if e = json.Unmarshal([]byte(`{"statement":"select 1","max_rows":0,"cursor":null,"unknown":"\ud800"}`), &q); e != nil || q.MaxRows == nil || *q.MaxRows != 0 {
		t.Fatal(q, e)
	}
	for _, raw := range []string{`{}`, `{"statement":null}`, `{"statement":"x","read_only":null}`, `{"statement":"x","max_rows":-1}`, `{"statement":"x","max_rows":1.0}`, `{"statement":"x","statement":"y"}`, `{"statement":"\ud800"}`} {
		if json.Unmarshal([]byte(raw), &q) == nil {
			t.Fatal("invalid source request", raw)
		}
	}
	if e = json.Unmarshal([]byte(`["x"]`), &q); e != nil || q.Statement != "x" {
		t.Fatal("serde positional defaults", q, e)
	}
}
func TestSourceBatchAndValueBudgets(t *testing.T) {
	a := model.MessageResult("first")
	a.Statement = ptr("first")
	b := model.ErroredBatchEntry("second", "fixture error")
	r := model.FoldBatchResults([]model.QueryResult{a, b})
	if r.Message == nil || *r.Message != "first" || len(r.MoreResults) != 1 || !r.MoreResults[0].Errored {
		t.Fatal(r)
	}
	if len([]rune(model.StatementPreview(strings.Repeat("界", 81)))) != 80 {
		t.Fatal("preview unicode cap")
	}
	if model.I64ToJSON(1<<53-1) != int64(1<<53-1) || model.I64ToJSON(1<<53) != "9007199254740992" || model.I64ToJSON(1<<53+1) != "9007199254740993" || model.U64ToJSON(math.MaxUint64) != "18446744073709551615" {
		t.Fatal("integer digits lost")
	}
	budget := model.NewByteBudget(5)
	if !budget.Charge(5) || budget.Charge(1) || budget.Used() != 6 {
		t.Fatal(budget)
	}
	long := strings.Repeat("界", model.MaxCellChars+2)
	v, clipped := model.CapCellTracked(map[string]any{"a": []any{long}})
	text := v.(map[string]any)["a"].([]any)[0].(string)
	if !clipped || !strings.HasSuffix(text, "…[truncated 2 chars]") {
		t.Fatal("cell provenance lost")
	}
}
func TestConfigCacheIdentityAndLifecycle(t *testing.T) {
	pw := "secretA"
	c := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Mysql, Host: "host", Port: 3306, Password: &pw, TLS: dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: true}, Params: map[string]json.RawMessage{"timezone": json.RawMessage(`"UTC"`)}})
	key := c.CacheKey()
	pw2 := "secretB"
	c.Password = &pw2
	key2 := c.CacheKey()
	if key2 == key {
		t.Fatal("same-length distinct passwords collided on cache key")
	}
	if strings.Contains(key, pw) || strings.Contains(key2, pw2) {
		t.Fatal("cache key exposed plaintext password")
	}
	c.Params["__read_only_execution"] = json.RawMessage(`true`)
	if c.CacheKey() != key2 {
		t.Fatal("temporary readonly leaked into pool key")
	}
	c.Params["timezone"] = json.RawMessage(`"Europe/Paris"`)
	if c.CacheKey() == key2 {
		t.Fatal("session timezone not scoped")
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", c, c), pw2) {
		t.Fatal("config debug leaked")
	}
	if _, e := json.Marshal(c); e == nil {
		t.Fatal("resolved credentials must not be serializable")
	}
	life := model.NewLifecycle()
	c.Lifecycle = life
	ctx, close := c.Context(context.Background())
	defer close()
	life.Retire()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("retirement not delivered")
	}
	if c.Check() == nil {
		t.Fatal("retired config admitted")
	}
}
func TestCancelTokenConcurrentOwnership(t *testing.T) {
	var token model.CancelToken
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			token.Set(model.QueryHandle{Kind: model.MysqlConnID, ID: uint64(id)})
			_ = token.Handle()
		}(i)
	}
	wg.Wait()
	if token.Handle() == nil {
		t.Fatal("cancel handle missing")
	}
}
func TestConfigCacheKeyDistinguishesSameLengthPasswordsWithoutLeak(t *testing.T) {
	engines := []dbconfig.Engine{dbconfig.Mysql, dbconfig.Postgres, dbconfig.Redis, dbconfig.Mongodb, dbconfig.Clickhouse}
	for _, engine := range engines {
		makeCfg := func(pw *string) model.Config {
			return model.FromConfig(dbconfig.ResolvedConfig{
				Engine:   engine,
				Host:     "127.0.0.1",
				Port:     engine.DefaultPort(),
				User:     ptr("otto"),
				Password: pw,
				Database: ptr("app"),
				Params:   map[string]json.RawMessage{},
			})
		}
		v1 := makeCfg(ptr("secret-v1"))
		v2 := makeCfg(ptr("secret-v2"))
		wrong := makeCfg(ptr("wrong-pw!"))
		empty := makeCfg(ptr(""))
		nilPW := makeCfg(nil)
		kV1 := v1.CacheKey()
		kV1Again := makeCfg(ptr("secret-v1")).CacheKey()
		kV2 := v2.CacheKey()
		kWrong := wrong.CacheKey()
		kEmpty := empty.CacheKey()
		kNil := nilPW.CacheKey()
		if kV1 != kV1Again {
			t.Fatalf("%s: CacheKey not deterministic for identical configs", engine)
		}
		if !strings.HasPrefix(kV1, string(engine)+"|") {
			t.Fatalf("%s: unexpected CacheKey prefix: %s", engine, kV1)
		}
		if kV1 == kV2 || kV1 == kWrong || kV2 == kWrong {
			t.Fatalf("%s: same-length passwords collided: v1=%s v2=%s wrong=%s", engine, kV1, kV2, kWrong)
		}
		if kNil == kEmpty || kEmpty == kV1 {
			t.Fatalf("%s: nil/empty password collided: nil=%s empty=%s v1=%s", engine, kNil, kEmpty, kV1)
		}
		for _, pair := range []struct {
			key, secret string
		}{{kV1, "secret-v1"}, {kV2, "secret-v2"}, {kWrong, "wrong-pw!"}} {
			if strings.Contains(pair.key, pair.secret) {
				t.Fatalf("%s: CacheKey leaked plaintext secret", engine)
			}
		}
	}
}
