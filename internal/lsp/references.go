package lsp

import (
	"context"
	"encoding/json"
	"errors"
)

var ErrReferenceLeaseUnavailable = errors.New("Go references require an initialized language server with the file open")
var ErrReferenceRequestFailed = errors.New("Go language server could not find references")

type documentLookupKind uint8

const (
	lookupReferences documentLookupKind = iota
	lookupDefinition
	lookupImplementation
)

type referenceReply struct {
	result json.RawMessage
	err    error
}

type referenceQuery struct {
	ctx    context.Context
	uris   []string
	line   uint32
	column uint32
	reply  chan referenceReply
	kind   documentLookupKind

	// Only the entry's multiplexer reads or writes the dispatch identity.
	id  uint64
	uri string
}

// OpenDocumentReferences sends one read-only request to a pre-existing lease.
// It must not attach a new editor client, initialize a server or change its documents.
func (p *Pool) OpenDocumentReferences(ctx context.Context, key PoolKey, uris []string, line, column uint32) (json.RawMessage, error) {
	return p.openDocumentLookup(ctx, key, uris, line, column, lookupReferences)
}

// OpenDocumentDefinition shares the same lease and cancellation as references.
func (p *Pool) OpenDocumentDefinition(ctx context.Context, key PoolKey, uris []string, line, column uint32) (json.RawMessage, error) {
	return p.openDocumentLookup(ctx, key, uris, line, column, lookupDefinition)
}

// OpenDocumentImplementation borrows the same existing open document lease.
func (p *Pool) OpenDocumentImplementation(ctx context.Context, key PoolKey, uris []string, line, column uint32) (json.RawMessage, error) {
	return p.openDocumentLookup(ctx, key, uris, line, column, lookupImplementation)
}

func (p *Pool) openDocumentLookup(ctx context.Context, key PoolKey, uris []string, line, column uint32, kind documentLookupKind) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	e := p.entries[key]
	available := e != nil && !e.closing && !p.closed
	p.mu.Unlock()
	if !available {
		return nil, ErrReferenceLeaseUnavailable
	}
	query := &referenceQuery{ctx: ctx, uris: append([]string(nil), uris...), line: line, column: column, reply: make(chan referenceReply, 1), kind: kind}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.life.Done():
		return nil, ErrReferenceLeaseUnavailable
	case <-e.done:
		return nil, ErrReferenceLeaseUnavailable
	case e.data <- data{references: query}:
	}
	select {
	case reply := <-query.reply:
		return reply.result, reply.err
	case <-ctx.Done():
		e.control(control{cancelReferences: query})
		return nil, ctx.Err()
	case <-e.done:
		return nil, ErrReferenceLeaseUnavailable
	case <-p.life.Done():
		return nil, ErrReferenceLeaseUnavailable
	}
}

func (m *mux) requestReferences(query *referenceQuery) {
	if query.ctx.Err() != nil {
		return
	}
	var initialization struct {
		Capabilities struct {
			ReferencesProvider     json.RawMessage
			DefinitionProvider     json.RawMessage
			ImplementationProvider json.RawMessage
			PositionEncoding       string
		}
	}
	_ = json.Unmarshal(m.initResult, &initialization)
	caps := initialization.Capabilities
	method, provider := "textDocument/references", string(caps.ReferencesProvider)
	switch query.kind {
	case lookupDefinition:
		method, provider = "textDocument/definition", string(caps.DefinitionProvider)
	case lookupImplementation:
		method, provider = "textDocument/implementation", string(caps.ImplementationProvider)
	}
	if !m.initDone || !m.initialized || (provider != "true" && (len(provider) == 0 || provider[0] != '{')) ||
		(caps.PositionEncoding != "" && caps.PositionEncoding != "utf-16") {
		query.reply <- referenceReply{err: ErrReferenceLeaseUnavailable}
		return
	}
	for _, uri := range query.uris {
		if m.docs[uri] != 0 {
			query.uri = uri
			break
		}
	}
	if query.uri == "" {
		query.reply <- referenceReply{err: ErrReferenceLeaseUnavailable}
		return
	}
	query.id = m.alloc()
	m.references[query.id] = query
	params := map[string]any{
		"textDocument": map[string]string{"uri": query.uri},
		"position":     map[string]uint32{"line": query.line, "character": query.column},
	}
	if query.kind == lookupReferences {
		params["context"] = map[string]bool{"includeDeclaration": true}
	}
	m.emit(map[string]any{"jsonrpc": "2.0", "id": query.id, "method": method, "params": params})
}

func (m *mux) cancelReferences(query *referenceQuery, reason error) {
	if m.references[query.id] != query {
		return
	}
	delete(m.references, query.id)
	m.emit(map[string]any{"jsonrpc": "2.0", "method": "$/cancelRequest", "params": map[string]uint64{"id": query.id}})
	query.reply <- referenceReply{err: reason}
}

func (m *mux) resolveReferences(id uint64, message map[string]json.RawMessage) bool {
	query := m.references[id]
	if query == nil {
		return false
	}
	delete(m.references, id)
	if result := message["result"]; len(result) != 0 && len(message["error"]) == 0 {
		query.reply <- referenceReply{result: result}
	} else {
		query.reply <- referenceReply{err: ErrReferenceRequestFailed}
	}
	return true
}
