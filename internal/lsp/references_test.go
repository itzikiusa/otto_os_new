package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestOpenDocumentReferencesCancelWithOnlyTheirOwnDocument(t *testing.T) {
	var requests []string
	m := newMux(func(body []byte) { requests = append(requests, string(body)) })
	m.attach(1, make(chan string, 4))
	m.initDone, m.initialized = true, true
	m.initResult = json.RawMessage(`{"capabilities":{"referencesProvider":true}}`)
	const a, b = "file:///root/a.go", "file:///root/b.go"
	open := func(uri string) {
		m.onClient(1, `{"method":"textDocument/didOpen","params":{"textDocument":{"uri":"`+uri+`"}}}`)
	}
	open(a)
	open(b)
	query := func(uri string) *referenceQuery {
		q := &referenceQuery{ctx: context.Background(), uris: []string{uri}, reply: make(chan referenceReply, 1)}
		m.requestReferences(q)
		return q
	}
	old := query(a)
	other := query(b)
	m.onClient(1, `{"method":"textDocument/didClose","params":{"textDocument":{"uri":"`+a+`"}}}`)
	if result := <-old.reply; !errors.Is(result.err, ErrReferenceLeaseUnavailable) {
		t.Fatal(result)
	}
	if m.docs[b] != 1 || len(m.references) != 1 || m.references[other.id] != other {
		t.Fatal("closing one document affected the other reference operation")
	}
	if len(requests) != 6 || !strings.Contains(requests[4], "$/cancelRequest") || !strings.Contains(requests[5], "didClose") {
		t.Fatal(requests)
	}
	late, _ := json.Marshal(map[string]any{"id": old.id, "result": []any{}})
	m.onServer(late)
	if len(old.reply) != 0 {
		t.Fatal("late references produced a second reply")
	}
	ok, _ := json.Marshal(map[string]any{"id": other.id, "result": []any{}})
	m.onServer(ok)
	if result := <-other.reply; result.err != nil || string(result.result) != "[]" {
		t.Fatal(result)
	}
	if len(m.clients) != 1 || m.docs[b] != 1 {
		t.Fatal("read-only references changed the editor lease")
	}
}
