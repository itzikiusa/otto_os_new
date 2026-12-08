package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkerDispatchesHostBrowserOperations(t *testing.T) {
	requests := strings.Join([]string{
		`{"version":1,"input":{"operation":"plan_tab_patch","tab_patch":{"mode":"live","current_title":"old","navigate":true,"title":"  Test\npage  "}}}`,
		`{"version":1,"input":{"operation":"project_history","history":{"index":2,"entry_count":3,"direction":"back"}},"telemetry":{"traceparent":"00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"}}`,
		`{"version":1,"input":{"operation":"project_history","history":{"index":0,"entry_count":1,"direction":"invalid"}}}`,
	}, "\n")
	var replies bytes.Buffer
	if err := serve(strings.NewReader(requests), &replies); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(&replies)
	type wireReply struct {
		Version   int             `json:"version"`
		Output    json.RawMessage `json:"output"`
		Error     string          `json:"error"`
		Telemetry json.RawMessage `json:"telemetry"`
	}
	next := func() wireReply {
		t.Helper()
		var result wireReply
		if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &result) != nil || result.Version != 1 {
			t.Fatalf("invalid response: %s", scanner.Bytes())
		}
		return result
	}
	if got := next(); got.Error != "" || string(got.Output) != `{"title":"Test page","fetch_reader_title":false}` || len(got.Telemetry) != 0 {
		t.Fatalf("unexpected tab response: %s, %s", got.Output, got.Error)
	}
	if got := next(); got.Error != "" || string(got.Output) != `{"can_go_back":true,"can_go_forward":false,"target":1}` ||
		!bytes.Contains(got.Telemetry, []byte(`"outcome":"ok"`)) {
		t.Fatalf("unexpected history response: %s, %s, %s", got.Output, got.Error, got.Telemetry)
	}
	if got := next(); got.Error == "" || len(got.Output) != 0 {
		t.Fatalf("invalid history input appeared valid: %s", got.Output)
	}
}

func TestReaderWorkerEnvelope(t *testing.T) {
	reply := process([]byte(`{"version":1,"input":{"operation":"extract_reader","reader":{"page_url":"https://reader.example/docs/","html":"<p>Reader article</p>"}}}`))
	body, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"version":1,"output":{"title":"","markdown":"Reader article","links":[]}}` {
		t.Fatalf("unexpected Reader worker reply: %s", body)
	}
	for _, frame := range []string{
		`{"version":1,"input":{"operation":"extract_reader"}}`,
		`{"version":1,"input":{"operation":"extract_reader","reader":{"page_url":"ftp://reader.example/","html":"<p>Reader article</p>"}}}`,
	} {
		reply = process([]byte(frame))
		if reply.Error == "" || reply.Output != nil {
			t.Fatalf("fixture unexpectedly qualified: %#v", reply)
		}
	}
}
