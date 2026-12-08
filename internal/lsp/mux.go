package lsp

import (
	"bytes"
	"encoding/json"
	"otto/internal/orderedjson"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type client struct {
	out  chan string
	open map[string]bool
}
type request struct {
	client uint64
	id     json.RawMessage
}
type mux struct {
	write          func([]byte)
	clients        map[uint64]*client
	pending        map[uint64]request
	references     map[uint64]*referenceQuery
	serverRequests map[string]request
	docs           map[string]int
	nextID         uint64
	initID         uint64
	initPending    bool
	initDone       bool
	initResult     json.RawMessage
	waiters        []request
	initialized    bool
}

func newMux(write func([]byte)) *mux {
	return &mux{write: write, clients: map[uint64]*client{}, pending: map[uint64]request{}, references: map[uint64]*referenceQuery{}, serverRequests: map[string]request{}, docs: map[string]int{}, nextID: 1}
}
func (m *mux) onControl(c control) {
	if c.cancelReferences != nil {
		m.cancelReferences(c.cancelReferences, c.cancelReferences.ctx.Err())
	} else if c.out != nil {
		m.attach(c.id, c.out)
	} else {
		m.detach(c.id)
	}
}

func (m *mux) attach(id uint64, out chan string) {
	m.clients[id] = &client{out: out, open: map[string]bool{}}
}
func (m *mux) emit(v any) {
	if b, e := json.Marshal(v); e == nil {
		m.write(b)
	}
}
func (m *mux) send(id uint64, text string) {
	if c := m.clients[id]; c != nil {
		select {
		case c.out <- text:
		default:
			m.detach(id)
		}
	}
}
func (m *mux) detach(id uint64) {
	c := m.clients[id]
	if c == nil {
		return
	}
	delete(m.clients, id)
	close(c.out)
	for uri := range c.open {
		m.releaseDoc(uri)
	}
	for key, r := range m.serverRequests {
		if r.client == id {
			delete(m.serverRequests, key)
			m.emit(map[string]any{"jsonrpc": "2.0", "id": r.id, "result": nil})
		}
	}
	for key, r := range m.pending {
		if r.client == id {
			delete(m.pending, key)
			m.emit(map[string]any{"jsonrpc": "2.0", "method": "$/cancelRequest", "params": map[string]any{"id": key}})
		}
	}
	kept := m.waiters[:0]
	for _, r := range m.waiters {
		if r.client != id {
			kept = append(kept, r)
		}
	}
	m.waiters = kept
}
func (m *mux) releaseDoc(uri string) {
	if m.docs[uri] == 0 {
		return
	}
	m.docs[uri]--
	if m.docs[uri] == 0 {
		delete(m.docs, uri)
		for _, query := range m.references {
			if query.uri == uri {
				m.cancelReferences(query, ErrReferenceLeaseUnavailable)
			}
		}
		m.emit(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didClose", "params": map[string]any{"textDocument": map[string]any{"uri": uri}}})
	}
}
func parseMessage(text []byte) map[string]json.RawMessage {
	if !utf8.Valid(text) {
		return nil
	}
	value, e := orderedjson.Decode(text)
	if e != nil {
		return nil
	}
	normalized, e := orderedjson.Marshal(value)
	if e != nil {
		return nil
	}
	var msg map[string]json.RawMessage
	if json.Unmarshal(normalized, &msg) != nil {
		return nil
	}
	return msg
}

// IDs have already been source-materialized once by parseMessage. Canonical
// map keys compare Value objects independent of member insertion order, while
// json.Number keeps source integer versus floating number representation.
func semanticID(id json.RawMessage) string {
	decoder := json.NewDecoder(bytes.NewReader(id))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return ""
	}
	normalized, e := json.Marshal(canonicalIDValue(value))
	if e != nil {
		return ""
	}
	return string(normalized)
}
func stringField(msg map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := msg[key]
	if !ok {
		return "", false
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || string(raw) == "null" {
		return "", false
	}
	return value, true
}
func docField(msg map[string]json.RawMessage) (string, bool) {
	return stringField(object(object(msg, "params"), "textDocument"), "uri")
}
func object(msg map[string]json.RawMessage, key string) map[string]json.RawMessage {
	var o map[string]json.RawMessage
	_ = json.Unmarshal(msg[key], &o)
	return o
}
func idOf(msg map[string]json.RawMessage) json.RawMessage {
	id := msg["id"]
	if len(id) == 0 || string(id) == "null" {
		return nil
	}
	return id
}
func (m *mux) alloc() uint64 { id := m.nextID; m.nextID++; return id }
func (m *mux) onClient(cid uint64, text string) {
	c := m.clients[cid]
	if c == nil {
		return
	}
	msg := parseMessage([]byte(text))
	if msg == nil {
		return
	}
	method, hasMethod := stringField(msg, "method")
	id := idOf(msg)
	if len(id) > 0 {
		if method == "initialize" {
			if m.initDone {
				b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": m.initResult})
				m.send(cid, string(b))
			} else if m.initPending {
				m.waiters = append(m.waiters, request{cid, id})
			} else {
				pid := m.alloc()
				msg["id"], _ = json.Marshal(pid)
				m.initID = pid
				m.initPending = true
				m.waiters = []request{{cid, id}}
				m.emit(msg)
			}
			return
		}
		if method == "shutdown" {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": nil})
			m.send(cid, string(b))
			return
		}
		if hasMethod {
			pid := m.alloc()
			m.pending[pid] = request{cid, id}
			msg["id"], _ = json.Marshal(pid)
			m.emit(msg)
			return
		}
		if _, ok := m.serverRequests[string(id)]; ok {
			delete(m.serverRequests, string(id))
			m.write([]byte(text))
		}
		return
	}
	switch method {
	case "initialized":
		if !m.initialized {
			m.initialized = true
			m.write([]byte(text))
		}
	case "exit":
	case "textDocument/didOpen":
		uri, hasURI := docField(msg)
		if !hasURI {
			return
		}
		newly := !c.open[uri]
		c.open[uri] = true
		if newly {
			m.docs[uri]++
		}
		if !newly || m.docs[uri] > 1 {
			m.emit(map[string]any{"jsonrpc": "2.0", "method": "textDocument/didClose", "params": map[string]any{"textDocument": map[string]any{"uri": uri}}})
		}
		m.write([]byte(text))
	case "textDocument/didClose":
		uri, hasURI := docField(msg)
		if !hasURI {
			return
		}
		if c.open[uri] {
			delete(c.open, uri)
			m.releaseDoc(uri)
		}
	case "$/cancelRequest":
		target := object(msg, "params")["id"]
		for pid, r := range m.pending {
			if r.client == cid && semanticID(r.id) == semanticID(target) {
				params := object(msg, "params")
				params["id"], _ = json.Marshal(pid)
				msg["params"], _ = json.Marshal(params)
				m.emit(msg)
				break
			}
		}
	default:
		if hasMethod {
			m.write([]byte(text))
		}
	}
}
func (m *mux) ids() []uint64 {
	ids := make([]uint64, 0, len(m.clients))
	for id := range m.clients {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
func (m *mux) onServer(body []byte) bool {
	msg := parseMessage(body)
	if msg == nil {
		return true
	}
	method, hasMethod := stringField(msg, "method")
	id := idOf(msg)
	if hasMethod {
		if len(id) > 0 {
			ids := m.ids()
			if len(ids) > 0 {
				target := ids[0]
				m.serverRequests[string(id)] = request{target, id}
				m.send(target, string(body))
			} else {
				var result any
				if method == "workspace/configuration" {
					var items []json.RawMessage
					_ = json.Unmarshal(object(msg, "params")["items"], &items)
					result = make([]any, len(items))
				}
				m.emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
			}
			return true
		}
		if method == "textDocument/publishDiagnostics" {
			uri, hasURI := stringField(object(msg, "params"), "uri")
			if !hasURI {
				return true
			}
			for _, cid := range m.ids() {
				if m.clients[cid].open[uri] {
					m.send(cid, string(body))
				}
			}
		} else {
			for _, cid := range m.ids() {
				m.send(cid, string(body))
			}
		}
		return true
	}
	if len(id) == 0 {
		return true
	}
	pid, e := strconv.ParseUint(string(id), 10, 64)
	if e != nil {
		return true
	}
	if m.initPending && m.initID == pid {
		result, ok := msg["result"]
		waiters := m.waiters
		m.waiters = nil
		m.initPending = false
		for _, w := range waiters {
			reply := map[string]any{"jsonrpc": "2.0", "id": w.id}
			if ok {
				reply["result"] = result
			} else if err, exists := msg["error"]; exists {
				reply["error"] = err
			} else {
				reply["result"] = nil
			}
			b, _ := json.Marshal(reply)
			m.send(w.client, string(b))
		}
		m.waiters = nil
		m.initPending = false
		if ok {
			m.initResult = result
			m.initDone = true
		}
		return ok
	}
	if m.resolveReferences(pid, msg) {
		return true
	}
	if r, ok := m.pending[pid]; ok {
		delete(m.pending, pid)
		msg["id"] = r.id
		b, _ := json.Marshal(msg)
		m.send(r.client, string(b))
	}
	return true
}

func canonicalIDValue(value any) any {
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			if n, e := strconv.ParseFloat(string(v), 64); e == nil && n == 0 {
				return json.Number("0.0")
			}
		}
		return v
	case []any:
		for i := range v {
			v[i] = canonicalIDValue(v[i])
		}
		return v
	case map[string]any:
		for k, x := range v {
			v[k] = canonicalIDValue(x)
		}
		return v
	default:
		return v
	}
}
