package k8shttp

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/streamguard"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"unicode/utf8"
)

type LogsOptions struct {
	RegistryOptions
	Runner k8s.LogRunner
}
type logsHandler struct {
	registryHandler
	runner k8s.LogRunner
}

func NewLogs(o LogsOptions) (http.Handler, error) {
	h, e := NewRegistry(o.RegistryOptions)
	if e != nil {
		return nil, e
	}
	return &logsHandler{*h.(*registryHandler), o.Runner}, nil
}
func matchLogs(path string) (id, ns, pod string, selector bool) {
	tail, ok := strings.CutPrefix(path, "/api/v1/k8s/clusters/")
	if !ok {
		return
	}
	p := strings.Split(tail, "/")
	if len(p) < 2 || p[0] == "" {
		return
	}
	if len(p) == 2 && p[1] == "logs" {
		return p[0], "", "", true
	}
	if len(p) == 5 && p[1] == "pods" && p[2] != "" && p[3] != "" && p[4] == "logs" {
		return p[0], p[2], p[3], false
	}
	return
}
func (h *logsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headResponse{w}
	}
	id, ns, pod, selector := matchLogs(r.URL.EscapedPath())
	if id == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	pattern := "/api/v1/k8s/clusters/{id}/pods/{ns}/{name}/logs"
	if selector {
		pattern = "/api/v1/k8s/clusters/{id}/logs"
	}
	telemetryrequest.SelectedRoute(r, pattern)
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return
	}
	a, ok := h.admit(w, r, pattern)
	if !ok {
		return
	}
	for _, p := range []struct {
		name  string
		value *string
	}{{"id", &id}, {"ns", &ns}, {"name", &pod}} {
		v, e := url.PathUnescape(*p.value)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+p.name+"`")
			return
		}
		*p.value = v
	}
	q, sel, qns, ok := logsQuery(w, r, selector)
	if !ok {
		return
	}
	target := k8s.PodLogTarget(pod)
	if selector {
		ns = qns
		if e := h.access.Check(r.Context(), a.EffectiveUser, id, "logs", &ns); e != nil {
			problem(w, r, e)
			return
		}
		ns = strings.TrimSpace(ns)
		sel = strings.TrimSpace(sel)
		if ns == "" || sel == "" {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "ns and selector are required"})
			return
		}
		target = k8s.SelectorLogTarget(sel)
	} else {
		if e := k8s.ValidateLogTarget(ns, target, q); e != nil {
			problem(w, r, e)
			return
		}
		if e := h.access.Check(r.Context(), a.EffectiveUser, id, "logs", &ns); e != nil {
			problem(w, r, e)
			return
		}
	}
	c, e := h.svc.Get(r.Context(), id)
	if e != nil {
		problem(w, r, e)
		return
	}
	k, e := h.svc.KubectlFor(r.Context(), c)
	if e != nil {
		problem(w, r, e)
		return
	}
	if q.Follow == nil || !*q.Follow {
		text, e := h.runner.Fetch(r.Context(), k, ns, target, q)
		if e != nil {
			problem(w, r, e)
			return
		}
		logHeaders(w)
		w.Header().Set("Content-Length", strconv.Itoa(len(text)))
		w.WriteHeader(200)
		_, _ = io.WriteString(w, text)
		return
	}
	body, e := h.runner.Follow(r.Context(), k, ns, target, q)
	if e != nil {
		problem(w, r, e)
		return
	}
	guard, e := streamguard.GuardBody(r.Context(), body, func(ctx context.Context) bool {
		current, e := identity.New(h.store).Get(ctx, a.EffectiveUser.ID)
		if e != nil {
			return false
		}
		have, e := access.NewGrantsRepo(h.store).CapabilityOf(ctx, current, access.Kubernetes)
		if e != nil || have < access.View {
			return false
		}
		yes, e := h.access.Allowed(ctx, current, id, "logs", &ns)
		return e == nil && yes
	})
	if e != nil {
		_ = body.Close()
		problem(w, r, e)
		return
	}
	defer guard.Close()
	logHeaders(w)
	w.WriteHeader(200)
	telemetryrequest.ResponseReady(r.Context(), 200)
	if r.Method == "HEAD" {
		return
	}
	flush, _ := w.(http.Flusher)
	buffer := make([]byte, 32*1024)
	for {
		n, e := guard.Read(buffer)
		if n > 0 {
			if _, we := w.Write(buffer[:n]); we != nil {
				return
			}
			if flush != nil {
				flush.Flush()
			}
		}
		if e != nil {
			return
		}
	}
}
func logHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
}
func logsQuery(w http.ResponseWriter, r *http.Request, selector bool) (k8s.LogsQuery, string, string, bool) {
	q := k8s.LogsQuery{}
	fields := []string{"container", "tail", "since", "previous", "follow", "timestamps"}
	required := []string{}
	if selector {
		fields = append([]string{"ns", "selector"}, fields...)
		required = []string{"ns", "selector"}
	}
	out := map[string]*string{}
	known := map[string]bool{}
	for _, name := range fields {
		known[name] = true
	}
	fail := func(message string) (k8s.LogsQuery, string, string, bool) {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+message)
		return q, "", "", false
	}
	// Parse primitive values as encountered, so the first malformed value wins
	// over a later duplicate/missing field, matching Serde's ordered visitor.
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		name, text, _ := strings.Cut(pair, "=")
		name = formComponent(name)
		if !known[name] {
			continue
		}
		if out[name] != nil {
			return fail("duplicate field `" + name + "`")
		}
		text = formComponent(text)
		out[name] = &text
		switch name {
		case "tail":
			n, e := strconv.ParseInt(text, 10, 64)
			if e != nil {
				why := "invalid digit found in string"
				if text == "" {
					why = "cannot parse integer from empty string"
				} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
					why = "number too large to fit in target type"
					if strings.HasPrefix(text, "-") {
						why = "number too small to fit in target type"
					}
				}
				return fail("tail: " + why)
			}
			q.Tail = &n
		case "previous", "follow", "timestamps":
			if text != "true" && text != "false" {
				return fail(name + ": provided string was not `true` or `false`")
			}
			v := text == "true"
			switch name {
			case "previous":
				q.Previous = &v
			case "follow":
				q.Follow = &v
			case "timestamps":
				q.Timestamps = &v
			}
		}
	}
	for _, name := range required {
		if out[name] == nil {
			return fail("missing field `" + name + "`")
		}
	}
	q.Container = out["container"]
	q.Since = out["since"]
	ns, sel := "", ""
	if selector {
		ns = *out["ns"]
		sel = *out["selector"]
	}
	return q, sel, ns, true
}
