package lsp

import (
	"encoding/json"
	"strings"
	"testing"
)

func muxFixture() (*mux, *[][]byte) {
	out := [][]byte{}
	return newMux(func(b []byte) { out = append(out, append([]byte{}, b...)) }), &out
}
func decode(t *testing.T, b []byte) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if e := json.Unmarshal(b, &m); e != nil {
		t.Fatal(e)
	}
	return m
}
func TestMuxCollidingIDsInitializeCacheAndOpaqueUTF16Positions(t *testing.T) {
	m, out := muxFixture()
	a := make(chan string, 10)
	b := make(chan string, 10)
	m.attach(1, a)
	m.attach(2, b)
	m.onClient(1, `{"id":1,"method":"initialize","params":{"capabilities":{"general":{"positionEncodings":["utf-16"]}}}}`)
	m.onClient(2, `{"id":"second","method":"initialize"}`)
	if len(*out) != 1 {
		t.Fatal(len(*out))
	}
	if !m.onServer([]byte(`{"id":1,"result":{"capabilities":{"hoverProvider":true}}}`)) {
		t.Fatal("init failed")
	}
	if string(decode(t, []byte(<-a))["id"]) != "1" || string(decode(t, []byte(<-b))["id"]) != `"second"` {
		t.Fatal("original init ids lost")
	}
	m.onClient(1, `{"id":7,"method":"textDocument/hover","params":{"position":{"line":2,"character":4},"text":"🦀"}}`)
	m.onClient(2, `{"id":7,"method":"textDocument/hover","params":{"position":{"line":2,"character":4},"text":"🦀"}}`)
	for _, body := range (*out)[1:] {
		if string(decode(t, body)["params"]) != `{"position":{"line":2,"character":4},"text":"🦀"}` {
			t.Fatal("opaque position payload changed", string(body))
		}
	}
	m.onServer([]byte(`{"id":3,"result":"b"}`))
	m.onServer([]byte(`{"id":2,"result":"a"}`))
	if string(decode(t, []byte(<-a))["result"]) != `"a"` || string(decode(t, []byte(<-b))["result"]) != `"b"` {
		t.Fatal("collision routing")
	}
	m.onClient(2, `{"id":"cached","method":"initialize"}`)
	if string(decode(t, []byte(<-b))["id"]) != `"cached"` || len(*out) != 3 {
		t.Fatal("initialize not cached")
	}
}
func TestMuxSourceCancellationDocsDiagnosticsAndServerRequests(t *testing.T) {
	m, out := muxFixture()
	a := make(chan string, 20)
	b := make(chan string, 20)
	m.attach(1, a)
	m.attach(2, b)
	open := `{"method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///r/a","text":"a"}}}`
	m.onClient(1, open)
	m.onServer([]byte(`{"method":"textDocument/publishDiagnostics","params":{"uri":"file:///r/a","diagnostics":[]}}`))
	<-a
	if len(b) != 0 {
		t.Fatal("diagnostic leaked")
	}
	m.onClient(2, open)
	if len(*out) != 3 {
		t.Fatal("second open did not reset", len(*out))
	}
	m.onClient(1, `{"method":"textDocument/didClose","params":{"textDocument":{"uri":"file:///r/a"}}}`)
	if len(*out) != 3 {
		t.Fatal("shared doc closed early")
	}
	m.onClient(2, `{"id":"x","method":"textDocument/hover"}`)
	m.onClient(2, `{"method":"$/cancelRequest","params":{"id":"x"}}`)
	if string(decode(t, (*out)[4])["params"]) != `{"id":1}` {
		t.Fatal(string((*out)[4]))
	}
	m.onServer([]byte(`{"id":"srv","method":"workspace/configuration","params":{"items":[{},{}]}}`))
	if len(a) != 1 || len(b) != 0 {
		t.Fatal("server request not oldest")
	}
	m.detach(1)
	if string(decode(t, (*out)[5])["result"]) != "null" {
		t.Fatal("orphan not neutral")
	}
	m.detach(2)
	if len(m.docs) != 0 || len(m.pending) != 0 {
		t.Fatal("detach leaked docs/pending")
	}
	m.onServer([]byte(`{"id":9,"method":"workspace/configuration","params":{"items":[{},{}]}}`))
	last := decode(t, (*out)[len(*out)-1])
	if string(last["result"]) != "[null,null]" {
		t.Fatal(string(last["result"]))
	}
}
func TestMuxLifecycleAndSlowClientDropsWithoutBlockingOthers(t *testing.T) {
	m, out := muxFixture()
	a := make(chan string, 1)
	b := make(chan string, 5)
	m.attach(1, a)
	m.attach(2, b)
	m.onClient(1, `{"method":"initialized"}`)
	m.onClient(2, `{"method":"initialized"}`)
	m.onClient(1, `{"id":4,"method":"shutdown"}`)
	if len(*out) != 1 || len(a) != 1 {
		t.Fatal("pool lifecycle forwarded")
	}
	m.onClient(1, `{"method":"exit"}`)
	m.onServer([]byte(`{"method":"window/logMessage","params":{"message":"a"}}`))
	if len(m.clients) != 1 || len(b) != 1 {
		t.Fatal("slow client stalled others")
	}
	m.onClient(2, `{"id":2,"method":"initialize"}`)
	if m.onServer([]byte(`{"id":1,"error":{"code":-1,"message":"failed"}}`)) {
		t.Fatal("failed initialize retained server")
	}
}
func TestMuxPreservesSourceEmptyStringMethodsAndDocumentURIs(t *testing.T) {
	m, out := muxFixture()
	a := make(chan string, 10)
	m.attach(1, a)
	m.onClient(1, `{"id":"empty-method","method":""}`)
	if len(*out) != 1 {
		t.Fatal("source empty-string method request dropped")
	}
	m.onClient(1, `{"method":"textDocument/didOpen","params":{"textDocument":{"uri":"","text":"x"}}}`)
	m.onServer([]byte(`{"method":"textDocument/publishDiagnostics","params":{"uri":"","diagnostics":[]}}`))
	if len(a) != 1 {
		t.Fatal("source empty URI diagnostics dropped")
	}
	m.onServer([]byte(`{"id":3,"method":"","params":{}}`))
	if len(a) != 2 {
		t.Fatal("source empty server method dropped")
	}
}

type shortWriter struct{ b []byte }

func (w *shortWriter) Write(b []byte) (int, error) {
	n := min(len(b), 2)
	w.b = append(w.b, b[:n]...)
	return n, nil
}
func TestFramingSourceWritesAllHeaderAndBodyBytes(t *testing.T) {
	w := &shortWriter{}
	if e := WriteMessage(w, []byte("hello")); e != nil || string(w.b) != "Content-Length: 5\r\n\r\nhello" {
		t.Fatal(string(w.b), e)
	}
}
func TestMuxSourceSemanticIDsAndStrictValueCapture(t *testing.T) {
	m, out := muxFixture()
	a := make(chan string, 10)
	m.attach(1, a)
	m.onClient(1, `{"method":"x","id":"\u0061"}`)
	m.onClient(1, `{"method":"$/cancelRequest","params":{"id":"a"}}`)
	if len(*out) != 2 {
		t.Fatal("escaped-equivalent string cancellation lost")
	}
	m.onClient(1, `{"method":"x","id":1e0}`)
	m.onClient(1, `{"method":"$/cancelRequest","params":{"id":1.0}}`)
	if len(*out) != 4 {
		t.Fatal("equivalent materialized numeric ID cancellation lost")
	}
	m.onClient(1, `{"method":"x","id":{"a":1,"b":2}}`)
	m.onClient(1, `{"method":"$/cancelRequest","params":{"id":{"b":2,"a":1}}}`)
	if len(*out) != 6 {
		t.Fatal("Value-equal object ID cancellation lost")
	}
	m.onServer([]byte(`{"method":"workspace/applyEdit","id":"\u0062"}`))
	<-a
	m.onClient(1, `{"id":"b","result":null}`)
	if len(*out) != 7 {
		t.Fatal("equivalent server response ID lost")
	}
	before := len(*out)
	for _, wire := range []string{`{"method":"x","params":{"value":"\ud800"}}`, `{"method":"x","params":{"value":1e400}}`, `{"method":"x","params":` + strings.Repeat("[", 130) + "0" + strings.Repeat("]", 130) + "}"} {
		m.onClient(1, wire)
		m.onServer([]byte(wire))
	}
	if len(*out) != before || len(a) != 0 {
		t.Fatal("source-invalid Value forwarded", len(*out), before, len(a))
	}
}
func TestMuxInitFanoutMovesWaitersBeforeSlowClientDetach(t *testing.T) {
	m, _ := muxFixture()
	a := make(chan string, 1)
	a <- "full"
	b, c := make(chan string, 3), make(chan string, 3)
	m.attach(1, a)
	m.attach(2, b)
	m.attach(3, c)
	for i := uint64(1); i <= 3; i++ {
		m.onClient(i, `{"method":"initialize","id":1}`)
	}
	m.onServer([]byte(`{"id":1,"result":{"capabilities":{}}}`))
	if len(b) != 1 || len(c) != 1 || len(m.clients) != 2 {
		t.Fatal("waiter fanout mutated on detach", len(b), len(c), len(m.clients))
	}
}
func TestMuxMalformedCloseNeverClosesLegitimateEmptyURI(t *testing.T) {
	m, out := muxFixture()
	a := make(chan string, 3)
	m.attach(1, a)
	m.onClient(1, `{"method":"textDocument/didOpen","params":{"textDocument":{"uri":"","text":"x"}}}`)
	m.onClient(1, `{"method":"textDocument/didClose","params":{"textDocument":{}}}`)
	if len(*out) != 1 || m.docs[""] != 1 {
		t.Fatal("malformed close mutated empty URI")
	}
	m.onClient(1, `{"method":"textDocument/didClose","params":{"textDocument":{"uri":""}}}`)
	if len(*out) != 2 || len(m.docs) != 0 {
		t.Fatal("valid empty URI close lost")
	}
}
func TestMuxSourceFloatSignedZeroIDEqualityKeepsIntegerDistinct(t *testing.T) {
	m, out := muxFixture()
	m.attach(1, make(chan string, 1))
	m.onClient(1, `{"id":-0.0,"method":"x"}`)
	m.onClient(1, `{"method":"$/cancelRequest","params":{"id":0.0}}`)
	if len(*out) != 2 {
		t.Fatal("source float signed-zero equality lost")
	}
	n, other := muxFixture()
	n.attach(1, make(chan string, 1))
	n.onClient(1, `{"id":0,"method":"x"}`)
	n.onClient(1, `{"method":"$/cancelRequest","params":{"id":0.0}}`)
	if len(*other) != 1 {
		t.Fatal("source integer/float ID kinds collapsed")
	}
}

func str(msg map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(msg[key], &s)
	return s
}

func docURI(msg map[string]json.RawMessage) string {
	return str(object(object(msg, "params"), "textDocument"), "uri")
}
