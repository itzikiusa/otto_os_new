package clickhouse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestDriverHasFullBoundaryAndSourceCapabilities(t *testing.T) {
	if driver, e := New(nil); e == nil || driver != nil {
		t.Fatal("accepted absent SQL parser")
	}
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	var _ model.Driver = driver
	c := driver.Capabilities()
	if driver.Engine() != model.Clickhouse || c.Engine != model.Clickhouse || !c.SQL || !c.Joins || !c.MultiStatement || !c.Cancel || !c.Explain || c.Transactions || c.DefaultPort != 8123 || c.QueryLanguage != "sql" || len(c.SchemaLevels) != 3 {
		t.Fatal(c)
	}
	_, e = driver.NativeGrants(context.Background(), fixtureConfig(8123))
	var failure core.Error
	if !errors.As(e, &failure) || failure.Kind != core.Forbidden {
		t.Fatal("source native ceiling unsupported default lost", e)
	}
	_, _, e = driver.ImportRows(context.Background(), fixtureConfig(8123), "table", nil, nil, 0, nil)
	if !errors.As(e, &failure) || failure.Kind != core.Invalid {
		t.Fatal("source unsupported import default lost", e)
	}
}
func TestDriverExecutesRealHTTPAndNormalizesServerFailure(t *testing.T) {
	var failed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == mapArraysProbeSQL {
			io.WriteString(w, "1\n")
			return
		}
		if failed.Load() {
			w.WriteHeader(500)
			io.WriteString(w, "Code: 241. DB::Exception: fixture failure")
			return
		}
		io.WriteString(w, `{"meta":[{"name":"n","type":"UInt64"}],"data":[["1"]],"rows":1}`)
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	max := uint64(2)
	result, e := driver.Run(context.Background(), cfg, model.QueryRequest{Statement: "SELECT fixture", MaxRows: &max})
	if e != nil || len(result.Rows) != 1 || result.AutoLimited == nil {
		t.Fatal(result, e)
	}
	failed.Store(true)
	_, e = driver.Run(context.Background(), cfg, model.QueryRequest{Statement: "SELECT fixture", MaxRows: &max})
	var failure core.Error
	if !errors.As(e, &failure) || failure.Kind != core.Upstream || failure.Detail != "Code: 241. DB::Exception: fixture failure" {
		t.Fatal("wrong source upstream mapping", e)
	}
}
