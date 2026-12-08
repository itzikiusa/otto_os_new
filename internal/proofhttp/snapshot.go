package proofhttp

import (
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"strconv"
)

type SnapshotResponse struct {
	SnapshotMeta
	Bundle     any    `json:"bundle"`
	ReportMD   string `json:"report_md"`
	ReportHTML string `json:"report_html"`
}

func snapshotResponse(s proof.Snapshot) SnapshotResponse {
	bundle, _ := orderedjson.Decode([]byte(s.BundleJSON))
	return SnapshotResponse{snapshotMeta(s), bundle, s.ReportMD, s.ReportHTML}
}
func (h *Handler) createSnapshot(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "CreateSnapshotReq", Fields: []httpjson.Field{{Name: "note", Kind: httpjson.String, Nullable: true, Default: true}}})
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	row, err := h.o.Service.CreateSnapshot(r.Context(), pack, text(fields, "note"), a.EffectiveUser.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, snapshotResponse(row))
}
func (h *Handler) listSnapshots(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Viewer)
	if err != nil {
		problem(w, r, err)
		return
	}
	rows, err := h.repo.ListSnapshots(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	out := make([]SnapshotMeta, 0, len(rows))
	for _, v := range rows {
		out = append(out, snapshotMeta(v))
	}
	writeJSON(w, r, 200, out)
}
func (h *Handler) getSnapshot(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	row, err := h.repo.GetSnapshot(r.Context(), params["id"])
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = h.check(r.Context(), a, row.WorkspaceID, auth.Viewer); err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, snapshotResponse(row))
}
func (h *Handler) report(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	values, ok := sourceQuery(w, r, map[string]queryKind{"format": queryString})
	if !ok {
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Viewer)
	if err != nil {
		problem(w, r, err)
		return
	}
	html := values.Get("format") == "html"
	body, err := h.o.Service.RenderReport(r.Context(), pack.ID, html)
	if err != nil {
		problem(w, r, err)
		return
	}
	contentType := "text/markdown; charset=utf-8"
	if html {
		contentType = "text/html; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write([]byte(body))
	}
}
