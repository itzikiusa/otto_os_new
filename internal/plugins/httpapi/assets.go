package httpapi

import (
	"net/http"
	"os"
	"otto/internal/telemetryrequest"
	"otto/internal/transcript"
	"path/filepath"
	"strconv"
	"strings"
)

func (h *Handler) asset(w http.ResponseWriter, r *http.Request, path string) {
	raw := strings.TrimPrefix(path, "/plugins/")
	rawSlug, tail, _ := strings.Cut(raw, "/")
	if tail != "ui" && !strings.HasPrefix(tail, "ui/") {
		http.NotFound(w, r)
		return
	}
	pattern := "/plugins/{slug}/ui/{*path}"
	if tail == "ui" {
		pattern = "/plugins/{slug}/ui"
	} else if tail == "ui/" {
		pattern = "/plugins/{slug}/ui/"
	}
	telemetryrequest.SelectedRoute(r, pattern)
	if r.Method != "GET" && r.Method != "HEAD" {
		methodNotAllowed(w, "GET,HEAD")
		return
	}
	slug, ok := pathValue(w, r, rawSlug, "slug")
	if !ok {
		return
	}
	relative := strings.TrimPrefix(tail, "ui")
	relative = strings.TrimPrefix(relative, "/")
	relative, ok = pathValue(w, r, relative, "path")
	if !ok {
		return
	}
	if relative == "" {
		relative = "index.html"
	}
	p, err := h.o.Manager.Registry().Get(r.Context(), slug)
	if err != nil || p == nil || !p.Enabled || p.UIDir == nil {
		w.WriteHeader(404)
		return
	}
	base := transcript.JoinPath(p.Source, *p.UIDir)
	if filepath.IsAbs(*p.UIDir) {
		base = *p.UIDir
	}
	target := transcript.JoinPath(base, relative)
	if filepath.IsAbs(relative) {
		target = relative
	}
	canonicalBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	canonicalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	canonicalSource, err := filepath.EvalSymlinks(p.Source)
	if err != nil {
		w.WriteHeader(403)
		return
	}
	if !under(canonicalSource, canonicalBase) || !under(canonicalBase, canonicalTarget) {
		w.WriteHeader(403)
		return
	}
	body, err := os.ReadFile(canonicalTarget)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	w.Header().Set("Content-Type", assetMIME(canonicalTarget))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write(body)
	}
}
func under(base, target string) bool {
	base, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(base, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func assetMIME(path string) string {
	switch filepath.Ext(path) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".woff2":
		return "font/woff2"
	default:
		return "application/octet-stream"
	}
}
