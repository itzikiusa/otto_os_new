package handoverhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/handover"
	"otto/internal/httpjson"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Options struct {
	Service *handover.Service
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type Handler struct{ o Options }

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("handover HTTP requires actual service, authentication and source host guards")
	}
	return &Handler{o: o}, nil
}
func Match(path string) (pattern, id, action string, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) < 6 || len(parts) > 7 || parts[0] != "" || parts[1] != "api" || parts[2] != "v1" || parts[3] != "sessions" || parts[4] == "" || parts[5] != "handover" {
		return
	}
	action = "begin"
	pattern = "/api/v1/sessions/{id}/handover"
	if len(parts) == 7 {
		switch parts[6] {
		case "brief", "retry", "acknowledge":
			action = parts[6]
			pattern += "/" + action
		default:
			return "", "", "", false
		}
	}
	return pattern, parts[4], action, true
}
func Handles(path string) bool { _, _, _, ok := Match(path); return ok }

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(b []byte) (int, error) {
	if w.Header().Get("Content-Length") == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	}
	return len(b), nil
}
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func problem(w http.ResponseWriter, e error)     { code, p := core.AsProblem(e); write(w, code, p) }
func write(w http.ResponseWriter, status int, v any) {
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(v); e != nil {
		status = 500
		_, p := core.AsProblem(e)
		out.Reset()
		_ = enc.Encode(p)
	}
	b := strings.TrimSuffix(out.String(), "\n")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write([]byte(b))
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pattern, rawID, action, ok := Match(r.URL.EscapedPath())
	if !ok {
		problem(w, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	originalWriter := w
	if r.Method == http.MethodHead {
		w = headWriter{w}
	}
	telemetryrequest.SelectedRoute(r, pattern)
	ctx, release, e := h.o.Service.Admit(r.Context())
	if e != nil {
		_, p := core.AsProblem(e)
		write(w, http.StatusServiceUnavailable, p)
		return
	}
	defer release()
	originalBody := r.Body
	callback := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(callback)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stop() {
			<-callback
		}
	}()
	r = r.WithContext(ctx)
	a, e := h.o.Resolve(r)
	if e != nil {
		problem(w, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		problem(w, core.Error{Kind: core.Unauthorized})
		return
	}
	if e = h.o.Guard(r, a, pattern); e != nil {
		problem(w, e)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
		return
	}
	id, e := url.PathUnescape(rawID)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return
	}
	var result any
	switch action {
	case "begin":
		req, ok := decodeBegin(w, r)
		if !ok {
			return
		}
		result, e = h.o.Service.Begin(ctx, a.EffectiveUser, id, req)
	case "brief":
		req, ok := decodeBrief(w, r)
		if !ok {
			return
		}
		result, e = h.o.Service.Brief(ctx, a.EffectiveUser, id, req)
	case "retry":
		delivery, ok := decodeAction(w, r)
		if !ok {
			return
		}
		result, e = h.o.Service.Retry(ctx, a.EffectiveUser, id, delivery)
	case "acknowledge":
		delivery, ok := decodeAction(w, r)
		if !ok {
			return
		}
		result, e = h.o.Service.Acknowledge(ctx, a.EffectiveUser, id, delivery)
	}
	if e != nil {
		problem(w, e)
		return
	}
	write(w, 200, result)
}
