package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Run against the disposable seeded server only. Two addresses are required so
// ClickHouse's native and HTTP catalog transports are matched in the same run.
func TestClickHouseCatalogRealFixture(t *testing.T) {
	httpAddress, nativeAddress := os.Getenv("OTTO_TEST_CLICKHOUSE_HTTP_ADDR"), os.Getenv("OTTO_TEST_CLICKHOUSE_NATIVE_ADDR")
	if httpAddress == "" && nativeAddress == "" {
		t.Skip("requires the disposable ClickHouse catalog fixture")
	}
	parser := os.Getenv("OTTO_TEST_SQLAST_BINARY")
	if parser == "" || httpAddress == "" || nativeAddress == "" {
		t.Fatal("fixture requires a parser and both loopback transports")
	}
	var httpOutput map[string]any
	for _, fixture := range []struct{ transport, address string }{{"http", httpAddress}, {"native", nativeAddress}} {
		t.Run(fixture.transport, func(t *testing.T) {
			host, portText, err := net.SplitHostPort(fixture.address)
			port, parseErr := strconv.ParseUint(portText, 10, 16)
			if err != nil || parseErr != nil || host != "127.0.0.1" || port == 0 {
				t.Fatal("fixture must use port-assigned loopback addresses")
			}
			requests, send := io.Pipe()
			receive, replies := io.Pipe()
			done := make(chan error, 1)
			go func() {
				err := serveClickHouseDriver(parser, requests, replies)
				replies.CloseWithError(err)
				done <- err
			}()
			t.Cleanup(func() {
				receive.Close()
				send.Close()
				if err := <-done; err != nil {
					t.Error(err)
				}
			})
			encoder, decoder := json.NewEncoder(send), json.NewDecoder(receive)
			var id int
			config := map[string]any{"host": host, "port": port, "database": "otto_catalog", "user": "otto_reader",
				"password": os.Getenv("OTTO_TEST_CLICKHOUSE_PASSWORD"), "tls": map[string]any{"mode": "disabled"},
				"params": map[string]any{"transport": fixture.transport}}
			call := func(operation string, parameters map[string]any) redisResponse {
				t.Helper()
				id++
				request := map[string]any{"version": 1, "id": id, "operation": operation, "config": config}
				for k, v := range parameters {
					request[k] = v
				}
				if err := encoder.Encode(request); err != nil {
					t.Fatal(err)
				}
				var reply redisResponse
				if err := decoder.Decode(&reply); err != nil {
					t.Fatal(err)
				}
				if reply.Version != 1 || reply.ID != uint64(id) {
					t.Fatalf("bad envelope for %s: %+v", operation, reply)
				}
				return reply
			}
			output := make(map[string]any)
			check := func(label, op string, params map[string]any) any {
				t.Helper()
				reply := call(op, params)
				if reply.Error != nil || reply.Output == nil {
					t.Fatalf("%s: %+v", op, reply.Error)
				}
				output[label] = reply.Output
				return reply.Output
			}
			root := check("root", "schema_root", nil).(map[string]any)
			if root["server_version"] == "" || root["server_version"] == nil {
				t.Fatalf("database catalog did not report its version: %+v", root)
			}
			for _, node := range root["nodes"].([]any) {
				if node.(map[string]any)["label"] == "otto_hidden_catalog" {
					t.Fatalf("read-only account received a database outside its grants: %+v", root)
				}
			}
			tables := check("children", "schema_children", map[string]any{"path": "db:otto_catalog", "filter": "EVENTS"}).([]any)
			if len(tables) != 2 || tables[0].(map[string]any)["kind"] != "table" || tables[1].(map[string]any)["kind"] != "view" {
				t.Fatalf("table and view classification: %+v", tables)
			}
			path := map[string]any{"path": "db:otto_catalog/table:events"}
			columns := check("columns", "schema_children", path).([]any)
			if len(columns) != 4 || columns[2].(map[string]any)["detail"] != "Nullable(String)" {
				t.Fatalf("unexpected column types: %+v", columns)
			}
			search := check("search", "search_objects", map[string]any{"search": map[string]any{
				"q": "events", "schema": "otto_catalog", "limit": 1}}).(map[string]any)
			if search["truncated"] != true || len(search["hits"].([]any)) != 1 {
				t.Fatalf("search limit: %+v", search)
			}
			detail := check("detail", "object_detail", path).(map[string]any)
			if detail["ddl"] == nil || detail["row_count"] != float64(2) || !reflect.DeepEqual(detail["primary_key"], []any{"id"}) {
				t.Fatalf("metadata missing DDL, row count or primary key: %+v", detail)
			}
			graph := check("graph", "schema_graph_bulk", map[string]any{"schema": "otto_catalog", "max_tables": 1}).(map[string]any)["graph"].(map[string]any)
			if graph["truncated"] != true || len(graph["tables"].([]any)) != 1 || len(graph["edges"].([]any)) != 0 {
				t.Fatalf("unexpected graph: %+v", graph)
			}
			snapshot := check("completion", "completion_snapshot", map[string]any{"schema": "otto_catalog"}).(map[string]any)
			stats := snapshot["objects"].([]any)[0].(map[string]any)["fields"].([]any)
			if stats[0].(map[string]any)["rank"] != "pk" || stats[2].(map[string]any)["rank"] != "index" {
				t.Fatalf("missing completion index rank: %+v", stats)
			}
			if denied := call("schema_children", map[string]any{"path": "table:events"}); denied.Error == nil || denied.Error.Code != "invalid" {
				t.Fatalf("invalid catalog path: %+v", denied)
			}
			config["password"] = "wrong_fixture_password"
			if denied := call("schema_root", nil); denied.Error == nil || denied.Error.Code != "upstream" ||
				!strings.Contains(strings.ToLower(denied.Error.Detail), "authentication") || strings.Contains(denied.Error.Detail, "wrong_fixture_password") {
				t.Fatalf("authentication rejection: %+v", denied)
			}
			if fixture.transport == "http" {
				httpOutput = output
			} else if !reflect.DeepEqual(httpOutput, output) {
				for key, actual := range output {
					if !reflect.DeepEqual(httpOutput[key], actual) {
						t.Errorf("%s HTTP and native differ:\nHTTP: %s\nNative: %s", key, fmt.Sprint(httpOutput[key]), fmt.Sprint(actual))
					}
				}
			}
		})
	}
}
