package runwithotto

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// HTTPOptions are host policy bindings, not user-selectable engine callbacks.
// The Runtime borrows the same selected Store used by the workspace authorizer.
type HTTPOptions struct {
	Runtime *Runtime
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}
type HTTPHandler struct {
	o     HTTPOptions
	roles *access.RoleChecker
}

func NewHTTP(o HTTPOptions) (*HTTPHandler, error) {
	if o.Runtime == nil || o.Runtime.o.Service == nil || o.Resolve == nil || o.Guard == nil {
		return nil, errors.New("Run With Otto HTTP requires actual runtime, authentication and feature policy")
	}
	return &HTTPHandler{o: o, roles: access.NewRoleChecker(o.Runtime.o.Service.o.Store)}, nil
}

type runHTTPRoute struct{ method, path, action string }

var runHTTPRoutes = []runHTTPRoute{
	{"GET", "/api/v1/workspaces/{wid}/runs", "list"}, {"POST", "/api/v1/workspaces/{wid}/runs", "launch"},
	{"GET", "/api/v1/workspaces/{wid}/runs/detect", "detect"}, {"GET", "/api/v1/runs/{id}", "get"},
	{"GET", "/api/v1/runs/{id}/events", "events"}, {"POST", "/api/v1/runs/{id}/approve", "approve"},
	{"POST", "/api/v1/runs/{id}/cancel", "cancel"}, {"POST", "/api/v1/runs/{id}/open-pr", "open-pr"},
}

func runHTTPMatch(pattern, path string) (map[string]string, bool) {
	a, b := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return nil, false
	}
	params := map[string]string{}
	for i, part := range a {
		if strings.HasPrefix(part, "{") {
			if b[i] == "" {
				return nil, false
			}
			v, e := url.PathUnescape(b[i])
			if e != nil {
				return nil, false
			}
			params[part[1:len(part)-1]] = v
		} else if part != b[i] {
			return nil, false
		}
	}
	return params, true
}
func (h *HTTPHandler) MatchedTemplate(req *http.Request) string {
	for _, route := range runHTTPRoutes {
		if _, ok := runHTTPMatch(route.path, req.URL.EscapedPath()); ok {
			return route.path
		}
	}
	return ""
}
func (h *HTTPHandler) Handles(req *http.Request) bool { return h.MatchedTemplate(req) != "" }

type runHEADWriter struct{ http.ResponseWriter }

func (w runHEADWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w runHEADWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	original := w
	if req.Method == "HEAD" {
		w = runHEADWriter{w}
	}
	allow := []string{}
	for _, route := range runHTTPRoutes {
		params, ok := runHTTPMatch(route.path, req.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(req, route.path)
		allow = append(allow, route.method)
		if route.method == "GET" {
			allow = append(allow, "HEAD")
		}
		if req.Method != route.method && !(req.Method == "HEAD" && route.method == "GET") {
			continue
		}
		a, err := h.o.Resolve(req)
		if err != nil {
			runProblem(w, err)
			return
		}
		if err = h.o.Guard(req, a, route.path); err != nil {
			runProblem(w, err)
			return
		}
		for name, value := range params {
			if !utf8.ValidString(value) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+name+"`")
				return
			}
		}
		ctx, done, err := h.o.Runtime.admit(req.Context())
		if err != nil {
			runProblem(w, err)
			return
		}
		// Shutdown owns admitted response IO too. Deadline support is optional on
		// ResponseWriter; the original writer remains visible through HEAD wrapping.
		interrupted := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			defer close(interrupted)
			c := http.NewResponseController(original)
			_ = c.SetReadDeadline(time.Now())
			_ = c.SetWriteDeadline(time.Now())
			if req.Body != nil {
				_ = req.Body.Close()
			}
		})
		defer func() {
			if !stop() {
				<-interrupted
			}
			done()
		}()
		h.dispatch(w, req.WithContext(ctx), a, route.action, params)
		return
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	runProblem(w, core.Error{Kind: core.NotFound, Detail: "no such route: " + req.URL.EscapedPath()})
}
func runProblem(w http.ResponseWriter, err error) {
	status, body := core.AsProblem(err)
	runJSON(w, status, body)
}
func runJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		status = 500
		data = []byte(`{"code":"internal","message":"internal: JSON encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
