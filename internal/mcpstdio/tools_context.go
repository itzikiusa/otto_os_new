package mcpstdio

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/mcp"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/profiles"
	"otto/internal/orderedjson"
)

type toolsEnabledInfo struct {
	names     []string
	uiGranted bool
	filter    *profiles.Filter
}
type toolsEnableCache struct {
	at   time.Time
	info toolsEnabledInfo
}
type toolsGatewayCache struct {
	at    time.Time
	tools []any
}
type toolsContext struct {
	audits                   *toolsAuditGroup
	http                     *toolsHTTP
	stderr                   io.Writer
	logMu                    sync.Mutex
	enabledLock, gatewayLock chan struct{}
	enabled                  *toolsEnableCache
	gateway                  *toolsGatewayCache
	now                      func() time.Time
	advertised               atomic.Bool
	listingLock              chan struct{}
	visibleNames             []string
	notifyMu                 sync.Mutex
	notify                   func(any) bool
	uiNoticePending          bool
}

func newToolsContext(h *toolsHTTP, stderr io.Writer) *toolsContext {
	return &toolsContext{audits: newToolsAuditGroup(), http: h, stderr: stderr, enabledLock: make(chan struct{}, 1), gatewayLock: make(chan struct{}, 1), listingLock: make(chan struct{}, 1), now: time.Now}
}
func toolsLock(ctx context.Context, lock chan struct{}) bool {
	select {
	case lock <- struct{}{}:
		if ctx.Err() != nil {
			<-lock
			return false
		}
		return true
	case <-ctx.Done():
		return false
	}
}
func (c *toolsContext) log(format string, args ...any) {
	c.logMu.Lock()
	defer c.logMu.Unlock()
	fmt.Fprintf(c.stderr, "ottod mcp-tools: "+format+"\n", args...)
}
func (c *toolsContext) enabledInfo(ctx context.Context, fresh bool) *toolsEnabledInfo {
	if !toolsLock(ctx, c.enabledLock) {
		return nil
	}
	defer func() { <-c.enabledLock }()
	if !fresh && c.enabled != nil && c.now().Sub(c.enabled.at) < 5*time.Second {
		info := c.enabled.info
		info.names = append([]string(nil), info.names...)
		return &info
	}
	info, err := c.fetchEnabled(ctx)
	if err != nil {
		c.log("control-plane tool list unavailable: %s — governed otto.* tools (e.g. otto_create_pr) will NOT appear on this stdio surface", err)
		return nil
	}
	c.enabled = &toolsEnableCache{at: c.now(), info: *info}
	return info
}
func (c *toolsContext) fetchEnabled(ctx context.Context) (*toolsEnabledInfo, error) {
	answer, err := c.http.json(ctx, http.MethodGet, toolsEnabledPath(c.http.creds.profiles), nil, toolsCallTimeout)
	if err == nil {
		info := &toolsEnabledInfo{names: []string{}, filter: toolsParseFilter(answer)}
		info.uiGranted, _ = serverValue(answer, "ui_granted").(bool)
		names, _ := serverValue(answer, "enabled").([]any)
		for _, name := range names {
			if text, ok := name.(string); ok {
				info.names = append(info.names, text)
			}
		}
		return info, nil
	}
	if !strings.Contains(err.Error(), "404") {
		return nil, err
	}
	answer, err = c.http.json(ctx, http.MethodGet, "/mcp/otto-server", nil, toolsCallTimeout)
	if err != nil {
		return nil, err
	}
	info := &toolsEnabledInfo{names: []string{}}
	tools, _ := serverValue(answer, "tools").([]any)
	for _, tool := range tools {
		enabled, _ := serverValue(tool, "enabled").(bool)
		name, ok := serverValue(tool, "name").(string)
		if enabled && ok {
			info.names = append(info.names, name)
		}
	}
	return info, nil
}
func (c *toolsContext) gatewayTools(ctx context.Context, fresh bool) []any {
	if !toolsLock(ctx, c.gatewayLock) {
		return []any{}
	}
	defer func() { <-c.gatewayLock }()
	if !fresh && c.gateway != nil && c.now().Sub(c.gateway.at) < 30*time.Second {
		return orderedjson.Clone(c.gateway.tools).([]any)
	}
	tools := []any{}
	if c.http.creds.workspaceID == nil {
		c.log("gateway tools skipped — session has no workspace_id; only the static read-only catalog is advertised")
	} else {
		ws := *c.http.creds.workspaceID
		answer, err := c.http.json(ctx, http.MethodGet, "/mcp/gateway/tools?workspace_id="+outward.Segment(ws), nil, toolsCallTimeout)
		if err != nil {
			c.log("gateway tools unavailable for workspace %s: %s — advertising the static read-only catalog only; write tools (e.g. comment_pr) will NOT appear on this stdio surface", ws, err)
		} else if rows, ok := serverValue(answer, "tools").([]any); ok {
			tools = rows
		}
	}
	c.gateway = &toolsGatewayCache{at: c.now(), tools: orderedjson.Clone(tools).([]any)}
	return tools
}
func (c *toolsContext) setNotify(send func(any) bool) {
	c.notifyMu.Lock()
	c.notify = send
	c.notifyMu.Unlock()
}
func (c *toolsContext) syncUIGrant(granted bool) {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	was := c.advertised.Load()
	if was == granted || !c.advertised.CompareAndSwap(was, granted) {
		return
	}
	if c.notify != nil {
		c.uiNoticePending = c.notify(toolsListChangedNotification()) || c.uiNoticePending
	}
}

func toolsListChangedNotification() any {
	return serverObject(orderedjson.Entry{Key: "jsonrpc", Value: "2.0"}, orderedjson.Entry{Key: "method", Value: "notifications/tools/list_changed"})
}

func (c *toolsContext) noteUIGrant(ctx context.Context, granted bool) {
	if !toolsLock(ctx, c.enabledLock) {
		return
	}
	defer func() { <-c.enabledLock }()
	if c.enabled != nil {
		c.enabled.info.uiGranted = granted
	}
}
func (c *toolsContext) listTools(ctx context.Context) ([]any, error) {
	return c.observeListing(ctx, false)
}

func (c *toolsContext) recheckListing(ctx context.Context) {
	_, _ = c.observeListing(ctx, true)
}

func (c *toolsContext) observeListing(ctx context.Context, recheck bool) ([]any, error) {
	if !toolsLock(ctx, c.listingLock) {
		return nil, ctx.Err()
	}
	defer func() { <-c.listingLock }()
	if recheck && c.visibleNames == nil {
		return nil, nil
	}
	tools, err := c.projectTools(ctx)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if name := serverString(tool, "name"); name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	changed := !slices.Equal(names, c.visibleNames)
	c.visibleNames = names
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	// A UI grant change may already have asked the client to re-list this catalog.
	if recheck && changed && !c.uiNoticePending && c.notify != nil {
		c.notify(toolsListChangedNotification())
	}
	c.uiNoticePending = false
	return tools, nil
}

func (c *toolsContext) projectTools(ctx context.Context) ([]any, error) {
	tools, err := toolsSourceCatalog(c.http.creds.source)
	if err != nil {
		return nil, err
	}
	reviewer := c.http.creds.source != nil && *c.http.creds.source == "vault-docs-review"
	if reviewer {
		return tools, nil
	}
	var enabled *toolsEnabledInfo
	var gateway []any
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); enabled = c.enabledInfo(ctx, false) }()
	go func() { defer wg.Done(); gateway = c.gatewayTools(ctx, false) }()
	wg.Wait()
	if enabled != nil {
		c.advertised.Store(enabled.uiGranted)
		governed, err := toolsGovernedListing(enabled.names, enabled.uiGranted)
		if err != nil {
			return nil, err
		}
		// The control-plane projection replaces colliding native schemas. Legacy
		// aliases remain callable when their canonical capability is enabled.
		allowed := map[string]bool{}
		for _, name := range enabled.names {
			allowed[name] = true
		}
		extras := make([]any, 0, len(tools))
		for _, tool := range tools {
			name := serverString(tool, "name")
			spec, err := toolsNativeGovernedSpec(name)
			if err != nil {
				return nil, err
			}
			if spec != nil {
				full, _ := spec["name"].(string)
				if !allowed[full] || name == "otto_"+strings.TrimPrefix(full, "otto.") {
					continue
				}
			}
			extras = append(extras, tool)
		}
		tools = append(extras, governed...)
	}
	for _, tool := range gateway {
		tools = append(tools, serverObject(orderedjson.Entry{Key: "name", Value: orderedjson.Clone(serverValue(tool, "name"))}, orderedjson.Entry{Key: "description", Value: orderedjson.Clone(serverValue(tool, "description"))}, orderedjson.Entry{Key: "inputSchema", Value: orderedjson.Clone(serverValue(tool, "inputSchema"))}))
	}
	tools, err = toolsScopeListing(tools, c.http.creds.source)
	if err != nil {
		return nil, err
	}
	if enabled != nil && enabled.filter != nil {
		tools = enabled.filter.RetainListed(tools)
	} else if c.http.creds.profiles != nil {
		// Only a daemon-resolved filter can describe a selected profile.
		return []any{}, nil
	}
	return tools, nil
}
func (c *toolsContext) gatewayCall(ctx context.Context, name string, args any) (any, bool, error) {
	if c.http.creds.workspaceID == nil {
		return nil, false, fmt.Errorf("gateway: no workspace context")
	}
	find := func(tools []any) any {
		for _, tool := range tools {
			if serverString(tool, "name") == name {
				return tool
			}
		}
		return nil
	}
	entry := find(c.gatewayTools(ctx, false))
	if entry == nil {
		entry = find(c.gatewayTools(ctx, true))
	}
	if entry == nil {
		return nil, false, fmt.Errorf("unknown gateway tool `%s`", name)
	}
	var sid any
	if c.http.creds.sessionID != nil {
		sid = *c.http.creds.sessionID
	}
	body := serverObject(orderedjson.Entry{Key: "server_id", Value: serverString(entry, "server_id")}, orderedjson.Entry{Key: "tool", Value: serverString(entry, "tool")}, orderedjson.Entry{Key: "arguments", Value: orderedjson.Clone(args)}, orderedjson.Entry{Key: "workspace_id", Value: *c.http.creds.workspaceID}, orderedjson.Entry{Key: "session_id", Value: sid})
	answer, err := c.http.json(ctx, http.MethodPost, "/mcp/gateway/invoke", body, mcp.GatewayCallTimeout)
	return answer, toolsEnvelopeError(answer), err
}
func toolsEnvelopeError(answer any) bool {
	decision := serverString(answer, "decision")
	explicit, _ := serverValue(answer, "is_error").(bool)
	return decision == "denied" || decision == "error" || explicit
}
func (c *toolsContext) governedCall(ctx context.Context, name string, args any) (any, bool, error) {
	spec, err := toolsGovernedSpec(name)
	if err != nil {
		return nil, false, err
	}
	if spec == nil {
		return nil, false, fmt.Errorf("`%s` is not a governed Otto tool", name)
	}
	full, _ := spec["name"].(string)
	info := c.enabledInfo(ctx, false)
	if info == nil {
		return nil, false, fmt.Errorf("`%s` is unavailable: the Otto MCP server tool list could not be read from the daemon", name)
	}
	enabled := false
	for _, entry := range info.names {
		enabled = enabled || entry == full
	}
	if !enabled {
		return nil, false, fmt.Errorf("`%s` (%s) is not enabled on the Otto MCP server — enable it under MCP → Otto server in Otto, then call it again", name, full)
	}
	arguments, ok := orderedjson.Clone(args).(*orderedjson.Object)
	if !ok {
		arguments = orderedjson.New()
	}
	required, _ := serverValue(spec["inputSchema"], "required").([]any)
	needsWS := false
	for _, key := range required {
		needsWS = needsWS || key == "workspace_id"
	}
	if _, present := arguments.Get("workspace_id"); needsWS && !present && c.http.creds.workspaceID != nil {
		arguments.Set("workspace_id", *c.http.creds.workspaceID)
	}
	body := serverObject(orderedjson.Entry{Key: "tool", Value: full}, orderedjson.Entry{Key: "arguments", Value: arguments}, orderedjson.Entry{Key: "wait_seconds", Value: json.Number("15")})
	reviewer := c.http.creds.source != nil && *c.http.creds.source == "vault-docs-review"
	if profile := c.http.creds.profiles; profile != nil && !reviewer {
		body.Set("profile", *profile)
	}
	answer, err := c.http.json(ctx, http.MethodPost, "/mcp/otto-tools/invoke", body, 205*time.Second)
	if err != nil {
		return nil, false, err
	}
	if toolsIsUITool(full) {
		if granted, ok := serverValue(answer, "ui_granted").(bool); ok {
			c.noteUIGrant(ctx, granted)
			c.syncUIGrant(granted)
		} else if fresh := c.enabledInfo(ctx, true); fresh != nil {
			c.syncUIGrant(fresh.uiGranted)
		}
	}
	return answer, toolsEnvelopeError(answer), nil
}
