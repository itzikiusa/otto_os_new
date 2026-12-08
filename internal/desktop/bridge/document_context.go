package bridge

import "context"

var retiredDocumentContext = func() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}()

// DocumentContext is a Go-only lifetime owned by the actual native view's
// current generation. Pages cannot construct a Caller or replace this context.
// Retained work must also remain joined by its owner; cancellation is not a
// claim that an arbitrary bound Go method has already returned.
func (c Caller) DocumentContext() context.Context {
	if c.transport == nil {
		return retiredDocumentContext
	}
	if _, err := c.transport.caller(c.frame); err != nil {
		return retiredDocumentContext
	}
	c.transport.mu.RLock()
	record, ok := c.transport.views[c.frame.ViewID]
	var document context.Context
	if ok && record.generation == c.frame.Generation {
		document = record.document
	}
	c.transport.mu.RUnlock()
	if document == nil {
		return retiredDocumentContext
	}
	return document
}
