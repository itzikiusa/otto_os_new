// Package snipshttp adapts source routes/snips.rs. The daemon mounts this
// handler behind its existing authenticated API policy, as with the source.
package snipshttp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"otto/internal/core"
	"otto/internal/snips"
	"otto/internal/telemetryrequest"
	"strings"
	"time"
)

var timeEpoch = time.Unix(0, 0)

type handler struct{ service *snips.Service }

func New(s *snips.Service) http.Handler { return &handler{service: s} }
func route(path string) (id, action, allow, pattern string) {
	if path == "/api/v1/snips" {
		return "", "", "GET,HEAD,POST", "/api/v1/snips"
	}
	if path == "/api/v1/snips/capture" {
		return "", "capture", "POST", "/api/v1/snips/capture"
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/snips/")
	if !ok {
		return
	}
	parts := strings.Split(tail, "/")
	if len(parts) > 2 || parts[0] == "" {
		return
	}
	id, err := url.PathUnescape(parts[0])
	if err != nil {
		return "", "", "", ""
	}
	if len(parts) == 1 {
		return id, "", "DELETE", "/api/v1/snips/{id}"
	}
	switch parts[1] {
	case "image":
		return id, "image", "GET,HEAD", "/api/v1/snips/{id}/image"
	case "annotated":
		return id, "annotated", "GET,HEAD,POST", "/api/v1/snips/{id}/annotated"
	case "copy":
		return id, "copy", "POST", "/api/v1/snips/{id}/copy"
	}
	return "", "", "", ""
}

// MatchedTemplate comes from the same route decision used by the leaf handler.
func MatchedTemplate(path string) string { _, _, _, pattern := route(path); return pattern }
func HandlesHTTP(path string) bool       { return MatchedTemplate(path) != "" }
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, err error) {
	status, problem := core.AsProblem(err)
	writeJSON(w, status, problem)
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, action, allow, pattern := route(r.URL.EscapedPath())
	if allow == "" {
		http.NotFound(w, r)
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	allowed := false
	for _, method := range strings.Split(allow, ",") {
		if method == r.Method {
			allowed = true
		}
	}
	if !allowed {
		w.Header().Set("Allow", strings.ReplaceAll(allow, ",", ", "))
		w.WriteHeader(405)
		return
	}
	if h.service == nil {
		fail(w, core.Error{Kind: core.Internal, Detail: "snips service unavailable"})
		return
	}
	if r.Method == "GET" || r.Method == "HEAD" {
		if id == "" {
			items, err := h.service.List(r.Context())
			if err != nil {
				fail(w, err)
				return
			}
			if r.Method == "HEAD" {
				w.Header().Set("Content-Type", "application/json")
				return
			}
			writeJSON(w, 200, items)
			return
		}
		h.image(w, r, id, action == "annotated")
		return
	}
	if r.Method == "DELETE" {
		if err := h.service.Delete(r.Context(), id); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(204)
		return
	}
	if action == "capture" {
		out, err := h.service.Capture(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, out)
		return
	}
	if action == "copy" {
		copied, err := h.service.Copy(r.Context(), id)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, struct {
			Copied bool `json:"copied"`
		}{copied})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, snips.MaxBodyBytes))
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(w, "Failed to buffer the request body: length limit exceeded", 413)
		} else {
			fail(w, err)
		}
		return
	}
	// Source annotated handler loads the sidecar before parsing/validating PNG.
	if action == "annotated" {
		if _, err := h.service.Load(r.Context(), id); err != nil {
			fail(w, err)
			return
		}
	}
	png, err := snips.BodyPNG(r.Header.Get("Content-Type"), body)
	if err != nil {
		fail(w, err)
		return
	}
	if action == "annotated" {
		copied, err := h.service.Annotate(r.Context(), id, png)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, 200, struct {
			Copied bool `json:"copied"`
		}{copied})
		return
	}
	item, err := h.service.Upload(r.Context(), png)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, 200, item)
}
func (h *handler) image(w http.ResponseWriter, r *http.Request, id string, annotation bool) {
	path, err := h.service.Image(r.Context(), id, annotation)
	if err != nil {
		fail(w, err)
		return
	}
	missing := "snip " + id
	if annotation {
		missing += " has no annotated image"
	}
	stat, err := os.Stat(path)
	if err != nil {
		fail(w, core.Error{Kind: core.NotFound, Detail: missing})
		return
	}
	nanos := int64(0)
	if !stat.ModTime().Before(timeEpoch) {
		nanos = stat.ModTime().UnixNano()
	}
	tag := fmt.Sprintf("W/\"%x-%x\"", stat.Size(), nanos)
	cache := "private, max-age=31536000, immutable"
	name := id + ".png"
	if annotation {
		cache = "private, no-cache"
		name = id + ".annotated.png"
	}
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimSpace(candidate) == tag {
			w.Header().Set("ETag", tag)
			w.Header().Set("Cache-Control", cache)
			w.WriteHeader(304)
			return
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		fail(w, core.Error{Kind: core.NotFound, Detail: missing})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", `inline; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", cache)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
