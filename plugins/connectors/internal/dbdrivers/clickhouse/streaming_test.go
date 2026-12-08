package clickhouse

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/ch-go/proto"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/exporter"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestStreamingHTTPRawPreservesNativeFormatAndExactBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == mapArraysProbeSQL {
			io.WriteString(w, "1\n")
			return
		}
		if string(body) != "SELECT fixture\nFORMAT JSONEachRow" || r.URL.Query().Get("output_format_json_array_of_rows") != "1" || r.URL.Query().Get("max_execution_time") != "" {
			t.Error("wrong native export request", string(body), r.URL.Query())
		}
		io.WriteString(w, "[{\"n\":1},{\"n\":2}]")
	}))
	defer server.Close()
	p := runParser(t)
	c := newConnections(p)
	cfg := httpFixtureConfig(t, server.URL)
	defer c.close(cfg.CacheKey())
	s := streaming{connections: c, parser: p}
	var out bytes.Buffer
	counts, e := s.ExportToWriter(context.Background(), cfg, "SELECT fixture", nil, model.JSON, nil, exporter.NewDirectWriter(&out))
	if e != nil || out.String() != `[{"n":1},{"n":2}]` || counts.Rows != 0 || counts.Bytes != uint64(out.Len()) {
		t.Fatal(counts, out.String(), e)
	}
}
func TestStreamingHTTPCapZeroWritesHeaderAndKills(t *testing.T) {
	killed := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) == mapArraysProbeSQL {
			io.WriteString(w, "1\n")
			return
		}
		if strings.HasPrefix(string(body), "KILL QUERY") {
			killed <- struct{}{}
			return
		}
		if string(body) != "SELECT fixture\nFORMAT JSONCompactEachRowWithNamesAndTypes" {
			t.Error(string(body))
		}
		io.WriteString(w, "[\"n\"]\n[\"UInt64\"]\n[\"1\"]\n")
	}))
	defer server.Close()
	p := runParser(t)
	c := newConnections(p)
	cfg := httpFixtureConfig(t, server.URL)
	defer c.close(cfg.CacheKey())
	s := streaming{connections: c, parser: p}
	var out bytes.Buffer
	zero := uint64(0)
	counts, e := s.ExportToWriter(context.Background(), cfg, "SELECT fixture", nil, model.CSVWithNames, &zero, exporter.NewDirectWriter(&out))
	if e != nil || out.String() != "n\n" || counts.Rows != 0 || counts.Bytes != 2 {
		t.Fatal(counts, out.String(), e)
	}
	select {
	case <-killed:
	case <-time.After(time.Second):
		t.Fatal("capped export omitted separate KILL")
	}
}
func TestStreamingNativeBlockCapAndLateException(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(map[bool]string{false: "cap", true: "late"}[late], func(t *testing.T) {
			address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
				if strings.HasPrefix(q.Body, "SET ") || strings.HasPrefix(q.Body, "KILL QUERY") {
					proto.ServerCodeEndOfStream.Encode(b)
					return
				}
				values := new(proto.ColUInt64)
				values.AppendArr([]uint64{1, 2, 3})
				fixtureNativeRows(b, []proto.InputColumn{{Name: "n", Data: values}}, 3)
				if late {
					fixtureNativeException(b, 241, "fixture late export error")
				} else {
					proto.ServerCodeEndOfStream.Encode(b)
				}
			})
			cfg := httpFixtureConfig(t, address)
			cfg.Params["transport"] = []byte(`"native"`)
			p := runParser(t)
			c := newConnections(p)
			defer c.close(cfg.CacheKey())
			s := streaming{connections: c, parser: p}
			var out bytes.Buffer
			var cap *uint64
			if !late {
				n := uint64(2)
				cap = &n
			}
			counts, e := s.ExportToWriter(context.Background(), cfg, "SELECT fixture", nil, model.CSVWithNames, cap, exporter.NewDirectWriter(&out))
			if late {
				if e == nil || !strings.Contains(e.Error(), "fixture late export error") {
					t.Fatal("late native error lost", e)
				}
			} else if e != nil || counts.Rows != 2 || out.String() != "n\n1\n2\n" {
				t.Fatal(counts, out.String(), e)
			}
		})
	}
}

func TestStreamingHTTPTruncatedBodyReportsFailureAndKillsOwnedQuery(t *testing.T) {
	const chunk = "name\n" + "value\n"
	queries := make(chan string, 2)
	cancels := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(body), "KILL QUERY") {
			cancels <- string(body)
			return
		}
		queries <- r.URL.Query().Get("query_id")
		w.Header().Set("Content-Length", "16384")
		_, _ = io.WriteString(w, chunk)
		w.(http.Flusher).Flush()
	}))
	defer server.Close()
	p := runParser(t)
	c := newConnections(p)
	cfg := httpFixtureConfig(t, server.URL)
	defer c.close(cfg.CacheKey())
	s := streaming{connections: c, parser: p}
	var out bytes.Buffer
	counts, err := s.ExportToWriter(context.Background(), cfg, "SELECT fixture", nil,
		model.CSVWithNames, nil, exporter.NewDirectWriter(&out))
	if err == nil || !strings.Contains(err.Error(), "unexpected EOF") ||
		counts != (model.ExportCounts{}) || out.String() != chunk {
		t.Fatalf("truncated stream: counts=%+v bytes=%q error=%v", counts, out.String(), err)
	}
	if len(queries) != 1 || len(cancels) != 1 {
		t.Fatalf("expected one export and one cancel, got %d %d", len(queries), len(cancels))
	}
	id := <-queries
	if id == "" || <-cancels != "KILL QUERY WHERE query_id = '"+id+"'" {
		t.Fatal("expected exact operation cancel")
	}
}
