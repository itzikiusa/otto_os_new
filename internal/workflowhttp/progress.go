package workflowhttp

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/workflows"
	"path/filepath"
	"strconv"
	"strings"
)

func confined(root, rel string) (string, bool) {
	if filepath.IsAbs(rel) {
		return "", false
	}
	for _, c := range strings.Split(filepath.ToSlash(rel), "/") {
		if c == ".." {
			return "", false
		}
	}
	return filepath.Join(root, rel), true
}
func (h *Handler) contextDir(v *workflows.WorkflowRun) {
	if dir, ok := confined(filepath.Join(h.o.DataDir, "workflow-context"), v.ID); ok {
		if m, e := os.Stat(dir); e == nil && m.IsDir() {
			v.ContextDir = &dir
		}
	}
}
func (h *Handler) gate(w http.ResponseWriter, r *http.Request, a auth.Context, id string) bool {
	head, e := h.o.Store.RunHead(r.Context(), id, false)
	if e == nil && head == nil {
		e = notfound("workflow run not found")
	}
	if e == nil {
		e = h.o.Policy.Workspace(r.Context(), a, head.WorkspaceID, auth.Viewer)
	}
	if e != nil {
		problem(w, r, e)
		return false
	}
	return true
}
func (h *Handler) progress(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	rev, ok := qint(w, q, "after_rev", 0)
	if !ok {
		return
	}
	if !h.gate(w, r, a, p["id"]) {
		return
	}
	raw, e := h.o.Progress.Progress(r.Context(), p["id"], rev)
	if e != nil {
		problem(w, r, e)
		return
	}
	var out map[string]json.RawMessage
	if e = json.Unmarshal(raw, &out); e != nil {
		problem(w, r, e)
		return
	}
	if string(out["changed"]) == "true" {
		if dir, ok := confined(filepath.Join(h.o.DataDir, "workflow-context"), p["id"]); ok {
			if m, e := os.Stat(dir); e == nil && m.IsDir() {
				var run map[string]json.RawMessage
				if json.Unmarshal(out["run"], &run) == nil {
					run["context_dir"], _ = json.Marshal(dir)
					out["run"], _ = json.Marshal(run)
				}
			}
		}
	}
	write(w, r, 200, out)
}

type cursor struct {
	Run        string `json:"run"`
	Generation int64  `json:"generation"`
	After      int64  `json:"after"`
}

func (h *Handler) checkpoints(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r)
	if !ok {
		return
	}
	var limit *uint64
	if values, exists := q["limit"]; exists {
		n, _ := strconv.ParseUint(strings.TrimPrefix(values[0], "+"), 10, 64)
		limit = &n
	}
	if !h.gate(w, r, a, p["id"]) {
		return
	}
	var c *cursor
	bad := func() { problem(w, r, invalid("invalid checkpoint cursor; reload checkpoints")) }
	if values, exists := q["cursor"]; exists {
		if len(values) != 1 {
			httpQueryError(w, "duplicate field `cursor`")
			return
		}
		v := values[0]
		if len(v) > 4096 || strings.ContainsAny(v, "\r\n") {
			bad()
			return
		}
		raw, e := base64.RawURLEncoding.Strict().DecodeString(v)
		if e != nil {
			bad()
			return
		}
		var decoded cursor
		if e = decodeCursor(raw, &decoded); e != nil || decoded.Run != p["id"] || decoded.After < 0 || decoded.Generation < 0 {
			bad()
			return
		}
		c = &decoded
	}
	var generation *int64
	after := int64(0)
	if c != nil {
		generation = &c.Generation
		after = c.After
	}
	n := uint64(100)
	if limit != nil {
		n = *limit
	}
	raw, e := h.o.Progress.CheckpointPage(r.Context(), p["id"], generation, after, int(min(n, uint64(200))))
	if e != nil {
		problem(w, r, e)
		return
	}
	var page map[string]json.RawMessage
	if e = json.Unmarshal(raw, &page); e != nil {
		problem(w, r, e)
		return
	}
	page["next_cursor"] = json.RawMessage("null")
	var next int64
	if string(page["next_after"]) != "null" && json.Unmarshal(page["next_after"], &next) == nil {
		var gen int64
		_ = json.Unmarshal(page["generation"], &gen)
		b, _ := json.Marshal(cursor{p["id"], gen, next})
		page["next_cursor"], _ = json.Marshal(base64.RawURLEncoding.EncodeToString(b))
	}
	delete(page, "next_after")
	write(w, r, 200, page)
}
func (h *Handler) checkpointDetail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	h.detail(w, r, a, p, true)
}
func (h *Handler) nodeDetail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	h.detail(w, r, a, p, false)
}
func (h *Handler) detail(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string, checkpoint bool) {
	if !h.gate(w, r, a, p["id"]) {
		return
	}
	v, e := h.o.Progress.Detail(r.Context(), p["id"], p["node_id"], checkpoint)
	result(w, r, v, e)
}
