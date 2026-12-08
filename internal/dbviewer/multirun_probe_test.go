package dbviewer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/dbdrivers/clickhouse"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMultiRunClickhouseProbesRealDriverReadonlyWithoutHistory(t *testing.T) {
	var mu sync.Mutex
	queries := []string{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sql := string(b)
		mu.Lock()
		queries = append(queries, sql)
		mu.Unlock()
		if strings.Contains(sql, "FROM system.settings") {
			io.WriteString(w, "0\n")
			return
		}
		if r.URL.Query().Get("readonly") != "2" {
			t.Error("native readonly missing", r.URL.RawQuery)
		}
		switch {
		case strings.Contains(sql, "system.macros"):
			io.WriteString(w, `{"meta":[{"name":"macro","type":"String"},{"name":"substitution","type":"String"}],"data":[["cluster","main"]],"rows":1}`)
		case strings.Contains(sql, "system.clusters"):
			io.WriteString(w, `{"meta":[{"name":"cluster","type":"String"},{"name":"hosts","type":"UInt64"},{"name":"local_hosts","type":"UInt64"},{"name":"remote_hosts","type":"UInt64"}],"data":[["main","3","1","3"]],"rows":1}`)
		case strings.Contains(sql, "system.databases"):
			io.WriteString(w, `{"meta":[{"name":"engine","type":"String"}],"data":[["Atomic"]],"rows":1}`)
		default:
			t.Error("unexpected native query", sql)
			w.WriteHeader(500)
		}
	}))
	defer peer.Close()
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		binary = mustValue(filepath.Abs("../../.cache/rust/sql-ast/debug/otto-sql-ast"))
	}
	parser := mustValue(sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 5 * time.Second, IdleTimeout: time.Second, QueueCapacity: 8}))
	t.Cleanup(func() { _ = parser.Close() })
	driver := mustValue(clickhouse.New(parser))
	s, _, c, _ := resolutionFixture(t)
	s.parser = parser
	s.registry.drivers[model.Clickhouse] = driver
	endpoint := mustValue(url.Parse(peer.URL))
	port := mustValue(strconv.Atoi(endpoint.Port()))
	params := mustValue(json.Marshal(map[string]any{"host": endpoint.Hostname(), "port": port, "transport": "http", "user": "default"}))
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='clickhouse',params_json=? WHERE id=?`, string(params), c.ID)
	mustOK(t, e)
	t.Cleanup(func() { _ = s.CloseConnection(context.Background(), c.ID) })
	node := "db:app"
	plan := mustValue(s.MultiRunPlan(context.Background(), "root", MultiRunSpec{Statement: "CREATE TABLE t (id UInt64) ENGINE=Memory", Targets: []MultiRunTarget{{ConnectionID: c.ID, Node: &node}}}))
	if plan.Targets[0].Cluster == nil || plan.Targets[0].Cluster.Source != "macro" || plan.Runs[0].Statement != "CREATE TABLE t ON CLUSTER main (id UInt64) ENGINE=Memory" {
		t.Fatal(plan)
	}
	mu.Lock()
	count := len(queries)
	mu.Unlock()
	if count != 4 {
		t.Fatal("probe count", count)
	}
	var history int
	mustOK(t, s.pool.Reader.QueryRow(`SELECT COUNT(*) FROM db_query_history WHERE connection_id=?`, c.ID).Scan(&history))
	if history != 0 {
		t.Fatal("topology probes added history", history)
	}
}
