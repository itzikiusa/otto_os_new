//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"errors"
	"fmt"
	"otto/internal/mcp/valuejson"
	"otto/internal/netguard"
	"sync"
	"time"
)

type Transport struct {
	Kind, Command, URL string
	Args               []string
	Env, Headers       map[string]string
	Guard              *netguard.Guard
}

type clientSlot struct {
	busy    bool
	session *liveSession
}
type Client struct {
	transport Transport
	mu        sync.Mutex
	slots     [2]clientSlot
	changed   chan struct{}
	ctx       context.Context
	cancel    context.CancelFunc
	closed    bool
}

func NewClient(transport Transport) *Client {
	transport.Args = append([]string(nil), transport.Args...)
	clone := func(m map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	transport.Env = clone(transport.Env)
	transport.Headers = clone(transport.Headers)
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{transport: transport, changed: make(chan struct{}), ctx: ctx, cancel: cancel}
}
func (c *Client) notifyLocked() { close(c.changed); c.changed = make(chan struct{}) }
func (c *Client) release(index int, session *liveSession) {
	c.mu.Lock()
	if c.closed {
		c.slots[index] = clientSlot{}
		c.notifyLocked()
		c.mu.Unlock()
		if session != nil {
			session.close()
		}
		return
	}
	c.slots[index] = clientSlot{session: session}
	c.notifyLocked()
	c.mu.Unlock()
}
func (c *Client) HasLiveSession() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	for _, s := range c.slots {
		if s.busy || s.session != nil {
			return true
		}
	}
	return false
}
func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.cancel()
	sessions := []*liveSession{}
	for i := range c.slots {
		if c.slots[i].session != nil {
			sessions = append(sessions, c.slots[i].session)
			c.slots[i].session = nil
		}
	}
	c.notifyLocked()
	c.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
}
func (c *Client) checkout(ctx context.Context) (int, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return -1, errors.New("MCP client closed")
	}
	free := -1
	busy := []int{}
	for i, s := range c.slots {
		if !s.busy && s.session != nil {
			c.slots[i].busy = true
			c.mu.Unlock()
			return i, nil
		}
		if s.busy {
			busy = append(busy, i)
		} else if free < 0 {
			free = i
		}
	}
	if free >= 0 {
		c.slots[free].busy = true
	}
	if len(busy) == 0 {
		c.mu.Unlock()
		return free, nil
	}
	c.mu.Unlock()
	wait := func(duration time.Duration, only []int) (int, error) {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		for {
			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				return -1, errors.New("MCP client closed")
			}
			for _, i := range only {
				if !c.slots[i].busy {
					c.slots[i].busy = true
					c.mu.Unlock()
					return i, nil
				}
			}
			changed := c.changed
			c.mu.Unlock()
			select {
			case <-changed:
			case <-ctx.Done():
				return -1, ctx.Err()
			case <-timer.C:
				return -1, errors.New("MCP server busy; try again")
			}
		}
	}
	chosen, err := wait(250*time.Millisecond, busy)
	if chosen >= 0 {
		if free >= 0 {
			c.release(free, nil)
		}
		return chosen, nil
	}
	if ctx.Err() != nil {
		if free >= 0 {
			c.release(free, nil)
		}
		return -1, ctx.Err()
	}
	if free >= 0 {
		return free, nil
	}
	_ = err
	return wait(OperationTimeout, []int{0, 1})
}
func (c *Client) requestContext(ctx context.Context) (context.Context, func()) {
	combined, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(c.ctx, cancel)
	return combined, func() { stop(); cancel() }
}
func (c *Client) ListTools(ctx context.Context) ([]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tools := []any{}
	var cursor *string
	seen := map[string]bool{}
	total := 0
	for range 128 {
		request := map[string]any{"method": "tools/list"}
		if cursor != nil {
			request["params"] = map[string]any{"cursor": *cursor}
		}
		result, err := c.op(ctx, request, nil)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return nil, errors.New("tool discovery timed out; catalog was not updated")
			}
			return nil, err
		}
		raw, err := valuejson.Marshal(result)
		if err != nil {
			return nil, err
		}
		total += len(raw)
		if total > 16*MaxBodyBytes {
			return nil, errors.New("tool catalog exceeds 16 MiB limit; catalog was not updated")
		}
		object := clientObject(result)
		page, ok := object["tools"].([]any)
		if !ok {
			return nil, errors.New("invalid tools/list response: expected tools array")
		}
		tools = append(tools, page...)
		next, present := object["nextCursor"]
		if !present || next == nil {
			return tools, nil
		}
		value, ok := next.(string)
		if !ok {
			return nil, errors.New("invalid tools/list nextCursor: expected string")
		}
		if seen[value] {
			return nil, errors.New("tools/list repeated a cursor; catalog was not updated")
		}
		seen[value] = true
		cursor = &value
	}
	return nil, errors.New("tool discovery exceeds 128 page limit; catalog was not updated")
}
func (c *Client) CallTool(ctx context.Context, name string, args any) (CallResult, error) {
	return c.CallToolChecked(ctx, name, args, nil)
}
func (c *Client) CallToolChecked(ctx context.Context, name string, args any, authorize func(context.Context) error) (CallResult, error) {
	result, err := c.op(ctx, map[string]any{"method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}, authorize)
	if err != nil {
		return CallResult{}, err
	}
	raw, _ := valuejson.Marshal(result)
	isError, _ := clientObject(result)["isError"].(bool)
	return CallResult{Content: result, IsError: isError, Bytes: len(raw)}, nil
}
func (c *Client) Health(ctx context.Context) error {
	ctx, done := c.requestContext(ctx)
	defer done()
	index, err := c.checkout(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	old := c.slots[index].session
	c.slots[index].session = nil
	c.mu.Unlock()
	if old != nil {
		old.close()
	}
	// Keep the freshly initialized session available for the next operation.
	var fresh *liveSession
	defer func() { c.release(index, fresh) }()
	fresh, err = c.open(ctx)
	return err
}
func (c *Client) op(ctx context.Context, request map[string]any, authorize func(context.Context) error) (any, error) {
	ctx, done := c.requestContext(ctx)
	defer done()
	index, err := c.checkout(ctx)
	if err != nil {
		return nil, &CheckedCallError{Cause: err}
	}
	keep := (*liveSession)(nil)
	defer func() { c.release(index, keep) }()
	check := func() error {
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return &CheckedCallError{Denied: true, Cause: err}
			}
		}
		return nil
	}
	if err = check(); err != nil {
		c.mu.Lock()
		keep = c.slots[index].session
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Lock()
	live := c.slots[index].session
	c.mu.Unlock()
	reused := live != nil
	if live == nil {
		live, err = c.open(ctx)
		if err != nil {
			return nil, &CheckedCallError{Cause: err}
		}
		c.mu.Lock()
		c.slots[index].session = live
		c.mu.Unlock()
		if err = check(); err != nil {
			live.close()
			return nil, err
		}
	}
	value, notDelivered, err := live.run(ctx, c.transport, request)
	if err == nil {
		keep = live
		return value, nil
	}
	live.close()
	if notDelivered && reused {
		stale := err
		if err = check(); err != nil {
			return nil, err
		}
		fresh, err := c.open(ctx)
		if err != nil {
			return nil, &CheckedCallError{Cause: err}
		}
		c.mu.Lock()
		c.slots[index].session = fresh
		c.mu.Unlock()
		if err = check(); err != nil {
			fresh.close()
			return nil, err
		}
		value, _, err = fresh.run(ctx, c.transport, request)
		if err == nil {
			keep = fresh
			return value, nil
		}
		fresh.close()
		return nil, &CheckedCallError{Cause: fmt.Errorf("%v (after stale session: %v)", err, stale)}
	}
	return nil, &CheckedCallError{Cause: err}
}
