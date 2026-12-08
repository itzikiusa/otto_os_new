package mcpstdio

import (
	"context"
	"fmt"
	"sync"
	"time"

	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"otto/internal/redact"
)

type toolsAuditGroup struct {
	mu     sync.Mutex
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newToolsAuditGroup() *toolsAuditGroup {
	ctx, cancel := context.WithCancel(context.Background())
	return &toolsAuditGroup{ctx: ctx, cancel: cancel}
}
func (c *toolsContext) audit(tool string, args any, ok bool, rows *int64) {
	if tool == "otto_api_upsert_request" {
		args = outward.RedactAPIUpsertIntent(args)
	}
	var rowValue any
	if rows != nil {
		rowValue = *rows
	}
	body := serverObject(orderedjson.Entry{Key: "tool", Value: tool}, orderedjson.Entry{Key: "arguments", Value: redact.RedactJSON(args).Value}, orderedjson.Entry{Key: "ok", Value: ok}, orderedjson.Entry{Key: "rows", Value: rowValue})
	group := c.audits
	group.mu.Lock()
	if group.closed {
		group.mu.Unlock()
		return
	}
	group.wg.Add(1)
	group.mu.Unlock()
	go func() {
		defer group.wg.Done()
		ctx, cancel := context.WithTimeout(group.ctx, 5*time.Second)
		defer cancel()
		response, err := c.http.request(ctx, "POST", "/mcp/tool-calls", body)
		if err != nil {
			c.log("audit append failed: %s", err)
			return
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			c.log("audit append refused: %s", response.Status)
		}
	}()
}
func (c *toolsContext) drainAudit(ctx context.Context) {
	group := c.audits
	group.mu.Lock()
	group.closed = true
	group.mu.Unlock()
	done := make(chan struct{})
	go func() { group.wg.Wait(); close(done) }()
	timer := time.NewTimer(6 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-timer.C:
	}
	group.cancel()
	<-done
}
func toolsErrorValue(err error) any {
	return serverObject(orderedjson.Entry{Key: "error", Value: fmt.Sprint(err)})
}
