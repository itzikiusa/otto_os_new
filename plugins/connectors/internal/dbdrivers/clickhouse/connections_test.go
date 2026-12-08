package clickhouse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
)

func TestConnectionsNegotiateOnlyFixedSQLBeforeUserQueryAndCache(t *testing.T) {
	var mu sync.Mutex
	queries := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		queries = append(queries, string(body))
		mu.Unlock()
		if string(body) == mapArraysProbeSQL {
			io.WriteString(w, "1\n")
			return
		}
		if r.URL.Query().Get("output_format_json_map_as_array_of_tuples") != "1" {
			t.Error("missing negotiated map setting")
		}
		io.WriteString(w, `{"meta":[{"name":"n","type":"UInt8"}],"data":[[1]],"rows":1}`)
	}))
	defer server.Close()
	c := newConnections(actualFormatParser(t))
	cfg := httpFixtureConfig(t, server.URL)
	for i := 0; i < 2; i++ {
		rows, e := c.rows(context.Background(), cfg, "SELECT 1 FORMAT CSV", queryOptions{})
		if e != nil || len(rows.Data) != 1 {
			t.Fatal(rows, e)
		}
	}
	c.close(cfg.CacheKey())
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 3 || queries[0] != mapArraysProbeSQL || queries[1] != queries[2] {
		t.Fatal(queries)
	}
}
func TestConnectionsNativeStandaloneOwnsClientAndTagsQuery(t *testing.T) {
	var mu sync.Mutex
	seen := []string{}
	address, hellos := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		mu.Lock()
		seen = append(seen, q.Body)
		mu.Unlock()
		if !strings.HasPrefix(q.Body, "SET ") {
			v := new(proto.ColStr)
			v.Append("yes")
			fixtureNativeRows(b, []proto.InputColumn{{Name: "n", Data: v}}, 1)
		}
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = []byte(`"native"`)
	c := newConnections(actualFormatParser(t))
	defer c.close(cfg.CacheKey())
	for i := 0; i < 2; i++ {
		rows, e := c.rows(context.Background(), cfg, "SELECT fixture", queryOptions{ID: "private-fixture"})
		if e != nil || len(rows.Data) != 1 {
			t.Fatal(rows, e)
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case <-hellos:
		case <-time.After(time.Second):
			t.Fatal("standalone reused shared client")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, query := range seen {
		if strings.HasPrefix(query, "SELECT ") {
			t.Fatal("untagged user native query", query)
		}
	}
}

func TestConnectionsCloseAndDetachCaptureOnlyOldNativeGeneration(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) { proto.ServerCodeEndOfStream.Encode(b) })
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = []byte(`"native"`)
	cfg.Params["__ch_session"] = []byte(`"fixture-session"`)
	c := newConnections(actualFormatParser(t))
	defer c.close(cfg.CacheKey())
	if _, e := c.rows(context.Background(), cfg, "SELECT fixture", queryOptions{}); e != nil {
		t.Fatal(e)
	}
	old, ok := c.native.GetReady(cfg.CacheKey())
	if !ok {
		t.Fatal("batch session not cached")
	}
	captured := c.detach(cfg.CacheKey())
	if old.client.IsClosed() {
		t.Fatal("detach closed captured connection")
	}
	if _, e := c.rows(context.Background(), cfg, "SELECT replacement", queryOptions{}); e != nil {
		t.Fatal(e)
	}
	replacement, ok := c.native.GetReady(cfg.CacheKey())
	if !ok || replacement == old {
		t.Fatal("replacement generation not admitted")
	}
	captured.close(cfg.CacheKey())
	if !old.client.IsClosed() {
		t.Fatal("captured old generation leaked")
	}
	if replacement.client.IsClosed() {
		t.Fatal("captured close killed replacement generation")
	}
	c.close(cfg.CacheKey())
	if !replacement.client.IsClosed() {
		t.Fatal("close leaked cached native session")
	}
}
