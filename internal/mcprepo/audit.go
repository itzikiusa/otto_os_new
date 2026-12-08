package mcprepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"unicode/utf8"
)

const ArgStringCap = 1024
const ArgStringEdge = 512
const ArgsJSONMaxBytes = 16 * 1024

func contentDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
func truncateArgument(text string) (string, bool) {
	chars := []rune(text)
	if len(chars) <= ArgStringCap {
		return text, false
	}
	return fmt.Sprintf("%s…[truncated: %d chars, sha256 %s]…%s", string(chars[:ArgStringEdge]), len(chars), contentDigest(text), string(chars[len(chars)-ArgStringEdge:])), true
}
func shapeArguments(value any) (any, bool) {
	changed := false
	switch v := value.(type) {
	case string:
		return truncateArgument(v)
	case []any:
		for i, item := range v {
			shaped, yes := shapeArguments(item)
			v[i] = shaped
			changed = changed || yes
		}
	case *orderedjson.Object:
		v.Range(func(key string, item any) bool {
			shaped, yes := shapeArguments(item)
			v.Set(key, shaped)
			changed = changed || yes
			return true
		})
	case map[string]any:
		for key, item := range v {
			shaped, yes := shapeArguments(item)
			v[key] = shaped
			changed = changed || yes
		}
	}
	return value, changed
}

// CapArgsJSON matches source mcp_audit.rs, including its byte-preserving short
// fast path. Callers redact first. This shapes stored audit arguments; it never
// truncates the arguments delivered to a server or changes execution policy.
func CapArgsJSON(original string) string {
	if len(original) <= ArgStringCap {
		return original
	}
	shaped := original
	if value, err := valuejson.DecodeOrdered([]byte(original)); err == nil {
		if value, changed := shapeArguments(value); changed {
			if raw, err := valuejson.Marshal(value); err == nil {
				shaped = string(raw)
			}
		}
	} else {
		text, _ := truncateArgument(original)
		raw, _ := valuejson.Marshal(text)
		shaped = string(raw)
	}
	if len(shaped) <= ArgsJSONMaxBytes {
		return shaped
	}
	head := 8 * 1024
	if head > len(shaped) {
		head = len(shaped)
	}
	for head < len(shaped) && head > 0 && !utf8.RuneStart(shaped[head]) {
		head--
	}
	tail := len(shaped) - 4*1024
	if tail < 0 {
		tail = 0
	}
	for tail < len(shaped) && !utf8.RuneStart(shaped[tail]) {
		tail++
	}
	marker := orderedjson.New()
	marker.Set("_otto_truncated", true)
	marker.Set("bytes", len(original))
	marker.Set("sha256", contentDigest(original))
	marker.Set("head", shaped[:head])
	marker.Set("tail", shaped[tail:])
	raw, _ := valuejson.Marshal(marker)
	return string(raw)
}

type Audit struct{ store *state.Store }

func NewAudit(store *state.Store) *Audit { return &Audit{store: store} }

// Record is append-only. Source CLI callers decide best-effort handling;
// governed service call-log insertion has a separate fail-closed contract.
func (r *Audit) Record(ctx context.Context, entry mcp.NewToolCall) error {
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO mcp_tool_calls(id,workspace_id,session_id,tool,args_json,ok,rows,created_at) VALUES(?,?,?,?,?,?,?,?)`, core.NewID(), entry.WorkspaceID, entry.SessionID, entry.Tool, CapArgsJSON(entry.ArgsJSON), entry.OK, entry.Rows, now())
	return dbError("mcp tool audit insert", err)
}
func (r *Audit) RecentForSession(ctx context.Context, id string, limit int64) ([]mcp.ToolCallRow, error) {
	rows, err := r.store.Reader.QueryContext(ctx, `SELECT id,workspace_id,session_id,tool,args_json,ok,rows,created_at FROM mcp_tool_calls WHERE session_id=? ORDER BY created_at DESC LIMIT ?`, id, limit)
	if err != nil {
		return nil, dbError("mcp tool audit query", err)
	}
	defer rows.Close()
	out := []mcp.ToolCallRow{}
	for rows.Next() {
		var v mcp.ToolCallRow
		var ok int64
		if err := rows.Scan(&v.ID, &v.WorkspaceID, &v.SessionID, &v.Tool, &v.ArgsJSON, &ok, &v.Rows, &v.CreatedAt); err != nil {
			return nil, dbError("mcp tool audit query", err)
		}
		v.OK = ok != 0
		out = append(out, v)
	}
	return out, dbError("mcp tool audit query", rows.Err())
}
