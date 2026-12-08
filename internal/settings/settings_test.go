package settings

import (
	"context"
	"encoding/json"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func raw(s string) json.RawMessage { return json.RawMessage(s) }
func fixture(t *testing.T) (*SettingsRepo, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "settings.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return New(s), s
}
func TestPutManyWritesEveryKeyAndRefreshesCache(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	if e := r.Put(ctx, "a", raw(`1`)); e != nil {
		t.Fatal(e)
	}
	if v, e := r.GetCached(ctx, "a", time.Minute); e != nil || string(v) != "1" {
		t.Fatal(string(v), e)
	}
	if e := r.PutMany(ctx, map[string]json.RawMessage{"a": raw(`2`), "b": raw(`{"x":true}`)}); e != nil {
		t.Fatal(e)
	}
	if v, e := r.GetCached(ctx, "a", time.Minute); e != nil || string(v) != "2" {
		t.Fatal(string(v), e)
	}
	if v, e := r.Get(ctx, "b"); e != nil || string(v) != `{"x":true}` {
		t.Fatal(string(v), e)
	}
}
func TestCacheWritesInvalidationTTLAndDatabaseIsolation(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	if e := r.Put(ctx, "probe", raw(`1`)); e != nil {
		t.Fatal(e)
	}
	v, e := r.GetCached(ctx, "probe", time.Minute)
	if e != nil || string(v) != "1" {
		t.Fatal(string(v), e)
	}
	v[0] = '9'
	v, e = r.GetCached(ctx, "probe", time.Minute)
	if e != nil || string(v) != "1" {
		t.Fatal("cache mutated through returned value")
	}
	if _, e = s.Writer.Exec(`UPDATE settings SET value_json='2' WHERE key='probe'`); e != nil {
		t.Fatal(e)
	}
	v, e = r.GetCached(ctx, "probe", time.Minute)
	if e != nil || string(v) != "1" {
		t.Fatal(string(v), e)
	}
	r2 := New(s)
	if e = r2.Put(ctx, "probe", raw(`3`)); e != nil {
		t.Fatal(e)
	}
	v, e = r.GetCached(ctx, "probe", time.Minute)
	if e != nil || string(v) != "3" {
		t.Fatal(string(v), e)
	}
	if e = r.Delete(ctx, "probe"); e != nil {
		t.Fatal(e)
	}
	v, e = r.GetCached(ctx, "probe", time.Minute)
	if e != nil || v != nil {
		t.Fatal(string(v), e)
	}
	other, _ := fixture(t)
	if e = other.Put(ctx, "probe", raw(`4`)); e != nil {
		t.Fatal(e)
	}
	v, e = r.GetCached(ctx, "probe", time.Minute)
	if e != nil || v != nil {
		t.Fatal("different DB mixed cache", string(v), e)
	}
	if e = r.Put(ctx, "probe", raw(`4`)); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE settings SET value_json='5' WHERE key='probe'`); e != nil {
		t.Fatal(e)
	}
	v, e = r.GetCached(ctx, "probe", 0)
	if e != nil || string(v) != "5" {
		t.Fatal(string(v), e)
	}
}
func TestPutManyIsAtomicAndAllNullAndPrecision(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	if e := r.Put(ctx, "a", raw(`1`)); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Writer.Exec(`CREATE TRIGGER fail_setting BEFORE INSERT ON settings WHEN NEW.key='z-fail' BEGIN SELECT RAISE(ABORT,'fixture failure');END`); e != nil {
		t.Fatal(e)
	}
	e := r.PutMany(ctx, map[string]json.RawMessage{"a": raw(`2`), "z-fail": raw(`true`)})
	if e == nil || !strings.Contains(e.Error(), "put setting:") {
		t.Fatal(e)
	}
	v, e := r.Get(ctx, "a")
	if e != nil || string(v) != "1" {
		t.Fatal("partial batch committed", string(v), e)
	}
	if e = r.Put(ctx, "precise", raw(`9007199254740993`)); e != nil {
		t.Fatal(e)
	}
	if e = r.Put(ctx, "null", raw(`null`)); e != nil {
		t.Fatal(e)
	}
	all, e := r.All(ctx)
	if e != nil || len(all) != 3 || string(all["precise"]) != "9007199254740993" || string(all["null"]) != "null" {
		t.Fatal(all, e)
	}
	v, e = r.Get(ctx, "missing")
	if e != nil || v != nil {
		t.Fatal(v, e)
	}
	if e = r.Delete(ctx, "missing"); e != nil {
		t.Fatal(e)
	}
}
func TestBadJSONAndSourceErrorContexts(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec(`INSERT INTO settings(key,value_json)VALUES('bad','invalid')`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Get(ctx, "bad"); e == nil || !strings.Contains(e.Error(), "bad json column:") {
		t.Fatal(e)
	}
	if _, e := r.All(ctx); e == nil {
		t.Fatal("all skipped corrupt JSON")
	}
	if _, e := s.Writer.Exec(`DROP TABLE settings`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Get(ctx, "x"); e == nil || !strings.Contains(e.Error(), "setting:") {
		t.Fatal(e)
	}
	if e := r.Put(ctx, "x", raw(`1`)); e == nil || !strings.Contains(e.Error(), "put setting:") {
		t.Fatal(e)
	}
	if e := r.Delete(ctx, "x"); e == nil || !strings.Contains(e.Error(), "delete setting:") {
		t.Fatal(e)
	}
	if _, e := r.All(ctx); e == nil || !strings.Contains(e.Error(), "settings:") {
		t.Fatal(e)
	}
}
func TestOttoMCPEnabledPrecedence(t *testing.T) {
	if OttoMCPEnabledKey != "otto_mcp_enabled" || PRDraftModelKey != "pr_draft_model" || PRDraftModelDefault != "haiku" || DefaultProviderKey != "default_provider" {
		t.Fatal("setting constants changed")
	}
	for _, tc := range []struct {
		v    json.RawMessage
		ws   string
		want bool
	}{{nil, "ws1", true}, {raw(`true`), "ws1", true}, {raw(`false`), "ws1", false}, {raw(`{"ws1":true,"ws2":false}`), "ws1", true}, {raw(`{"ws1":true,"ws2":false}`), "ws2", false}, {raw(`{"ws1":true,"ws2":false}`), "ws3", true}, {raw(`"yes"`), "ws1", true}, {raw(`{"ws1":null}`), "ws1", true}} {
		if got := OttoMCPEnabledFor(tc.v, tc.ws); got != tc.want {
			t.Fatal(string(tc.v), tc.ws, got)
		}
	}
}
func TestPRDraftModelFallback(t *testing.T) {
	for _, tc := range []struct {
		v    json.RawMessage
		want string
	}{{nil, "haiku"}, {raw(`""`), "haiku"}, {raw(`"   "`), "haiku"}, {raw(`true`), "haiku"}, {raw(`"sonnet"`), "sonnet"}, {raw(`"  opus  "`), "opus"}} {
		if got := PRDraftModelFrom(tc.v); got != tc.want {
			t.Fatal(string(tc.v), got)
		}
	}
}
func TestConcurrentCacheAndWrites(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if e := r.Put(ctx, "shared", raw(`true`)); e != nil {
					t.Error(e)
				}
				if _, e := r.GetCached(ctx, "shared", time.Minute); e != nil {
					t.Error(e)
				}
			}
		}()
	}
	wg.Wait()
}
