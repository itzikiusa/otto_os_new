package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestClickHouseBatchCapabilityDoesNotRequireAQuery(t *testing.T) {
	parserPath := os.Getenv("OTTO_CONNECTORS_SQL_AST_TEST")
	if parserPath == "" {
		t.Skip("set OTTO_CONNECTORS_SQL_AST_TEST to the private SQL AST fixture binary")
	}
	var input, output bytes.Buffer
	if err := json.NewEncoder(&input).Encode(clickHouseRequest{Version: protocolVersion, ID: 1, Operation: "batch_supported"}); err != nil {
		t.Fatal(err)
	}
	if err := serveClickHouseDriver(parserPath, &input, &output); err != nil {
		t.Fatal(err)
	}
	var reply redisResponse
	if err := json.NewDecoder(&output).Decode(&reply); err != nil || reply.ID != 1 || reply.Output != true || reply.Error != nil {
		t.Fatalf("unexpected batch capability reply: %+v, %v", reply, err)
	}
}

func TestClickHousePrivateWorkerQueriesResolvedProfile(t *testing.T) {
	parserPath := os.Getenv("OTTO_CONNECTORS_SQL_AST_TEST")
	if parserPath == "" {
		t.Skip("set OTTO_CONNECTORS_SQL_AST_TEST to the private SQL AST fixture binary")
	}
	seen := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		if req.Header.Get("X-ClickHouse-User") != "fixture" || req.Header.Get("X-ClickHouse-Key") != "fixture-secret" {
			t.Error("worker did not use the resolved fixture credentials")
		}
		if strings.Contains(string(body), "system.settings") {
			io.WriteString(w, "0\n")
			return
		}
		params := req.URL.Query()
		if params.Get("database") != "fixture_db" || params.Get("readonly") != "2" || params.Get("query_id") == "" {
			t.Errorf("resolved setting or execution tag missing: %v", params)
		}
		select {
		case seen <- string(body):
		default:
			t.Error("worker issued the query twice")
		}
		io.WriteString(w, "{\n\"meta\":[{\"name\":\"answer\",\"type\":\"UInt64\"}],\n\"data\":[\n[42],\n[43]\n],\n\"statistics\":{\"bytes_read\":16}\n}\n")
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	credentials := clickHouseConfig{Host: "127.0.0.1", Port: uint16(port), User: new("fixture"), Password: new("fixture-secret"), Database: new("fixture_db"),
		Params: map[string]json.RawMessage{"transport": json.RawMessage(`"http"`), "__read_only_execution": json.RawMessage("true")}}
	readReq, writeReq := io.Pipe()
	readReply, writeReply := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer writeReply.Close()
		done <- serveClickHouseDriver(parserPath, readReq, writeReply)
	}()
	defer readReply.Close()
	defer writeReq.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result := make(chan struct {
		Reply redisResponse
		Err   error
	}, 1)
	go func() {
		req := clickHouseRequest{Version: protocolVersion, ID: 1, Operation: "run", QueryKey: 11, Config: &credentials,
			Query: &model.QueryRequest{Statement: "SELECT 42 AS answer", MaxRows: new(uint64(1))}}
		var reply redisResponse
		err := json.NewEncoder(writeReq).Encode(req)
		if err == nil {
			err = json.NewDecoder(readReply).Decode(&reply)
		}
		result <- struct {
			Reply redisResponse
			Err   error
		}{reply, err}
	}()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case received := <-result:
		if received.Err != nil || received.Reply.Error != nil || received.Reply.ID != 1 {
			t.Fatalf("query failed: %#v", received)
		}
		raw, _ := json.Marshal(received.Reply.Output)
		var data model.QueryResult
		if err := json.Unmarshal(raw, &data); err != nil || len(data.Columns) != 1 || len(data.Rows) != 1 ||
			data.Columns[0].Name != "answer" || data.Rows[0][0] != float64(42) || !data.Truncated ||
			data.AutoLimited == nil || *data.AutoLimited != 1 {
			t.Fatalf("unexpected result %s (%v)", raw, err)
		}
	}
	if sent := <-seen; !strings.Contains(strings.ToUpper(sent), "LIMIT 2") {
		t.Fatalf("native connector did not cap the outgoing query: %q", sent)
	}
	writeReq.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestClickHousePrivateWorkerCancelsTheAdmittedQueryID(t *testing.T) {
	parserPath := os.Getenv("OTTO_CONNECTORS_SQL_AST_TEST")
	if parserPath == "" {
		t.Skip("set OTTO_CONNECTORS_SQL_AST_TEST to the private SQL AST fixture binary")
	}
	queryTags := make(chan string, 1)
	kills := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		sql := string(body)
		switch {
		case strings.Contains(sql, "system.settings"):
			io.WriteString(w, "0\n")
		case strings.HasPrefix(sql, "KILL QUERY"):
			kills <- sql
			io.WriteString(w, "OK\n")
		default:
			queryTags <- req.URL.Query().Get("query_id")
			select {
			case <-req.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("blocked query was not cancelled")
			}
		}
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	readReq, writeReq := io.Pipe()
	readReply, writeReply := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer writeReply.Close()
		done <- serveClickHouseDriver(parserPath, readReq, writeReply)
	}()
	defer readReply.Close()
	defer writeReq.Close()
	responses := make(chan redisResponse, 2)
	go func() {
		defer close(responses)
		decoder := json.NewDecoder(readReply)
		for range 2 {
			var reply redisResponse
			if decoder.Decode(&reply) != nil {
				return
			}
			responses <- reply
		}
	}()
	encoder := json.NewEncoder(writeReq)
	if err := encoder.Encode(clickHouseRequest{
		Version: protocolVersion, ID: 1, Operation: "run", QueryKey: 19,
		Config: &clickHouseConfig{Host: "127.0.0.1", Port: uint16(port),
			Params: map[string]json.RawMessage{"transport": json.RawMessage(`"http"`)}},
		Query: &model.QueryRequest{Statement: "SELECT 42 AS answer"},
	}); err != nil {
		t.Fatal(err)
	}
	var tag string
	select {
	case tag = <-queryTags:
		if tag == "" {
			t.Fatal("missing native cancellation tag")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("query never reached the fixture")
	}
	if err := encoder.Encode(clickHouseRequest{Version: protocolVersion, ID: 2, Operation: "cancel_query", QueryKey: 19}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case reply, ok := <-responses:
			if !ok || (reply.ID == 1 && reply.Error == nil) ||
				(reply.ID == 2 && (reply.Error != nil || reply.Output != true)) {
				t.Fatalf("unexpected cancellation reply: %+v", reply)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not settle the query and cancellation")
		}
	}
	select {
	case sql := <-kills:
		if !strings.Contains(sql, "'"+tag+"'") {
			t.Fatalf("cancel reached another query: %q", sql)
		}
	case <-time.After(time.Second):
		t.Fatal("engine cancellation never reached the fixture")
	}
	writeReq.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
