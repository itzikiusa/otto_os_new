package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClickHouseExportHandshakeAndExactJSON(t *testing.T) {
	parserPath := os.Getenv("OTTO_CONNECTORS_SQL_AST_TEST")
	if parserPath == "" {
		t.Skip("set OTTO_CONNECTORS_SQL_AST_TEST to the private SQL AST fixture binary")
	}
	var exports atomic.Int64
	const data = "[\n{\"answer\":[[\"key\",7]]}\n]\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		query, _ := io.ReadAll(request.Body)
		if strings.Contains(string(query), "system.settings") {
			io.WriteString(w, "1\n")
			return
		}
		exports.Add(1)
		params := request.URL.Query()
		if strings.TrimSpace(string(query)) != "SELECT 42 AS answer\nFORMAT JSONEachRow" ||
			params.Get("readonly") != "2" || params.Get("database") != "fixture_db" ||
			params.Get("query_id") == "" ||
			params.Get("output_format_json_array_of_rows") != "1" ||
			params.Get("output_format_json_quote_denormals") != "1" ||
			params.Get("output_format_json_map_as_array_of_tuples") != "1" ||
			params.Get("output_format_json_named_tuples_as_objects") != "0" {
			t.Errorf("export drift: %q, %s", query, params)
		}
		io.WriteString(w, data)
	}))
	defer server.Close()
	dir, err := os.MkdirTemp("/tmp", "chx-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	input, send := io.Pipe()
	receive, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- serveClickHouseDriver(parserPath, input, output)
		_ = output.Close()
	}()
	defer send.Close()
	defer receive.Close()
	requests := json.NewEncoder(send)
	replies := json.NewDecoder(receive)
	if err := requests.Encode(map[string]any{"version": protocolVersion, "id": 1, "operation": "export_supported"}); err != nil {
		t.Fatal(err)
	}
	var capability redisResponse
	if err := replies.Decode(&capability); err != nil || capability.Error != nil || capability.Output != true {
		t.Fatalf("export capability reply: %+v %v", capability, err)
	}
	port := server.Listener.Addr().(*net.TCPAddr).Port
	const nonce = "0123456789ABCDEFGHJKMNPQRS"
	for _, accepted := range []bool{false, true} {
		id := 2
		if accepted {
			id++
		}
		request := map[string]any{
			"version": protocolVersion, "id": id, "operation": "export",
			"config": map[string]any{"host": "127.0.0.1", "port": port,
				"params": map[string]any{"transport": "http", "__read_only_execution": true}},
			"export": map[string]any{"socket": socket, "nonce": nonce, "statement": "SELECT 42 AS answer",
				"node": "fixture_db", "format": "json"},
		}
		if err := requests.Encode(request); err != nil {
			t.Fatal(err)
		}
		_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
		peer, err := listener.AcceptUnix()
		if err != nil {
			t.Fatal(err)
		}
		_ = peer.SetDeadline(time.Now().Add(5 * time.Second))
		got := make([]byte, len(nonce))
		if _, err := io.ReadFull(peer, got); err != nil || string(got) != nonce {
			peer.Close()
			t.Fatalf("handshake = %q, %v", got, err)
		}
		if exports.Load() != 0 {
			peer.Close()
			t.Fatal("SQL issued before host acknowledgement")
		}
		ack := byte(0)
		if accepted {
			ack = 1
		}
		if _, err := peer.Write([]byte{ack}); err != nil {
			t.Fatal(err)
		}
		payload, err := io.ReadAll(peer)
		peer.Close()
		if err != nil {
			t.Fatal(err)
		}
		var reply redisResponse
		if err := replies.Decode(&reply); err != nil || reply.ID != uint64(id) {
			t.Fatalf("reply: %+v %v", reply, err)
		}
		if !accepted {
			if reply.Error == nil || len(payload) != 0 || exports.Load() != 0 {
				t.Fatalf("rejection: %+v %q", reply, payload)
			}
			continue
		}
		counts, ok := reply.Output.(map[string]any)
		if reply.Error != nil || !ok || counts["rows"] != float64(0) ||
			counts["bytes"] != float64(len(data)) || string(payload) != data || exports.Load() != 1 {
			t.Fatalf("wrong terminal result: %+v stream=%q exports=%d", reply, payload, exports.Load())
		}
	}
	_ = send.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
