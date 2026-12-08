// Package uibridge implements the daemon's owner-bound agent UI control lane.
// The pure policies here grant no access to native endpoints or documents.
package uibridge

import (
	"encoding/json"
	"math"
	"otto/internal/chronotime"
	"otto/internal/mcp/uicommands"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	MaxClientFrame = 64 * 1024
	MaxAgentRows   = 200
	MetaKey        = "ui_control"
)

type Pane string

const (
	Main Pane = "main"
	Side Pane = "side"
)

type DocInfo struct {
	ConnID       string          `json:"conn_id"`
	UserID       string          `json:"user_id"`
	ClientID     string          `json:"client_id"`
	WindowID     string          `json:"window_id"`
	Pane         Pane            `json:"pane"`
	HostWindowID *string         `json:"host_window_id,omitempty"`
	Route        string          `json:"route"`
	Module       string          `json:"module"`
	Focused      bool            `json:"focused"`
	Visible      bool            `json:"visible"`
	Capabilities map[string]bool `json:"-"`
	Activity     uint64          `json:"-"`
}
type PickKind uint8

const (
	None PickKind = iota
	Direct
	Open
)

type Target struct {
	Kind             PickKind
	ConnID, WindowID string
}

func rank(d DocInfo, shell bool) int {
	n := 0
	if d.Focused {
		n += 4
	}
	if d.Visible {
		n += 2
	}
	if shell && d.Pane == Main {
		n++
	}
	return n
}
func best(docs []DocInfo, shell bool, accept func(DocInfo) bool) *DocInfo {
	var out *DocInfo
	for _, d := range docs {
		if !accept(d) {
			continue
		}
		if out == nil || rank(d, shell) > rank(*out, shell) || rank(d, shell) == rank(*out, shell) && d.Activity >= out.Activity {
			c := d
			out = &c
		}
	}
	return out
}
func Pick(docs []DocInfo, user string, device *string, module, command string) Target {
	mine := []DocInfo{}
	local := []DocInfo{}
	for _, d := range docs {
		if d.UserID == user {
			mine = append(mine, d)
			if device == nil || d.ClientID == *device {
				local = append(local, d)
			}
		}
	}
	showing := func(d DocInfo) bool { return module == "shell" || d.Module == module }
	if len(local) == 0 {
		if d := best(mine, module == "shell", func(d DocInfo) bool { return showing(d) && d.Focused && d.Capabilities[command] }); d != nil {
			return Target{Kind: Direct, ConnID: d.ConnID}
		}
		return Target{Kind: None}
	}
	if d := best(local, module == "shell", func(d DocInfo) bool { return showing(d) && d.Capabilities[command] }); d != nil {
		return Target{Kind: Direct, ConnID: d.ConnID}
	}
	if module == "shell" {
		return Target{Kind: None}
	}
	if d := best(local, false, func(d DocInfo) bool { return d.Pane == Main && d.Capabilities["open"] }); d != nil {
		return Target{Kind: Open, ConnID: d.ConnID, WindowID: d.WindowID}
	}
	return Target{Kind: None}
}
func OpenedTarget(docs []DocInfo, user, window, module, command string) *string {
	d := best(docs, false, func(d DocInfo) bool {
		return d.UserID == user && d.Module == module && d.Capabilities[command] && (d.WindowID == window || d.HostWindowID != nil && *d.HostWindowID == window)
	})
	if d == nil {
		return nil
	}
	id := d.ConnID
	return &id
}
func get(value any, key string) (any, bool) {
	switch v := value.(type) {
	case *orderedjson.Object:
		return v.Get(key)
	case map[string]any:
		x, ok := v[key]
		return x, ok
	}
	return nil, false
}
func GrantState(meta any) *bool {
	record, _ := get(meta, MetaKey)
	enabled, _ := get(record, "enabled")
	if v, ok := enabled.(bool); ok {
		return &v
	}
	return nil
}
func GrantDecidedAt(meta any) *chronotime.Time {
	record, _ := get(meta, MetaKey)
	raw, _ := get(record, "granted_at")
	if s, ok := raw.(string); ok {
		if v, e := chronotime.ParseRFC3339(s); e == nil {
			return &v
		}
	}
	return nil
}
func RecentlyDenied(meta any, now chronotime.Time) bool {
	state := GrantState(meta)
	at := GrantDecidedAt(meta)
	return state != nil && !*state && at != nil && now.Sub(*at).NumSeconds() < 60
}
func GrantRecord(enabled bool, by string, now chronotime.Time) *orderedjson.Object {
	grant := orderedjson.New()
	grant.Set("enabled", enabled)
	grant.Set("granted_at", now.RFC3339())
	grant.Set("granted_by", by)
	meta := orderedjson.New()
	meta.Set(MetaKey, grant)
	return meta
}
func objectRange(value any, visit func(string, any) bool) bool {
	switch v := value.(type) {
	case *orderedjson.Object:
		v.Range(visit)
		return true
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !visit(k, v[k]) {
				break
			}
		}
		return true
	}
	return false
}
func ShapeResult(value any) any { return redact.RedactJSON(capRows(value)).Value }
func capRows(value any) any {
	if rows, ok := value.([]any); ok {
		out := make([]any, min(len(rows), MaxAgentRows))
		for i := range out {
			out[i] = capRows(rows[i])
		}
		return out
	}
	out := orderedjson.New()
	marks := []struct {
		key string
		n   int
	}{}
	if objectRange(value, func(k string, v any) bool {
		if a, ok := v.([]any); ok && len(a) > MaxAgentRows {
			marks = append(marks, struct {
				key string
				n   int
			}{k + "_truncated", len(a)})
		}
		out.Set(k, capRows(v))
		return true
	}) {
		for _, m := range marks {
			if _, exists := out.Get(m.key); !exists {
				out.Set(m.key, m.n)
			}
		}
		return out
	}
	return value
}
func WithVisibility(value any, visible bool) any {
	out := orderedjson.New()
	if objectRange(value, func(k string, v any) bool { out.Set(k, orderedjson.Clone(v)); return true }) {
		out.Set("ui_visible", visible)
		return out
	}
	out.Set("ui_visible", visible)
	out.Set("result", orderedjson.Clone(value))
	return out
}
func asU64(value any) (uint64, bool) {
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			return 0, false
		}
		n, e := strconv.ParseUint(string(v), 10, 64)
		return n, e == nil
	case uint64:
		return v, true
	case uint:
		return uint64(v), true
	case int:
		if v >= 0 {
			return uint64(v), true
		}
	case int64:
		if v >= 0 {
			return uint64(v), true
		}
	}
	return 0, false
}
func DeadlineFor(spec uicommands.Spec, args any) time.Duration {
	ms := spec.TimeoutMS
	raw, _ := get(args, "timeout_ms")
	properties, _ := get(spec.InputSchema, "properties")
	_, has := get(properties, "timeout_ms")
	if t, ok := asU64(raw); ok && has {
		if t > math.MaxUint64-15000 {
			t = math.MaxUint64
		} else {
			t += 15000
		}
		ms = max(t, ms)
	}
	return time.Duration(min(ms, uicommands.MaxTimeoutMS)) * time.Millisecond
}
func ExtendedDeadline(now, dispatched, current time.Time) time.Time {
	next := now.Add(120 * time.Second)
	cap := dispatched.Add(150 * time.Second)
	if next.After(cap) {
		next = cap
	}
	if current.After(next) {
		next = current
	}
	return next
}
func NormalizeCode(code string) string {
	switch code {
	case "cancelled_by_user", "invalid_args", "not_found", "forbidden":
		return code
	default:
		return "failed"
	}
}
