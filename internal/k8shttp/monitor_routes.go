package k8shttp

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/k8s"
	"otto/internal/telemetryrequest"
)

func matchMonitor(path string) (id, key, allow string) {
	if path == "/api/v1/k8s/monitor/overview" {
		return "", "overview", "GET,HEAD"
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/k8s/clusters/")
	if !ok {
		return
	}
	p := strings.Split(tail, "/")
	if len(p) < 2 || p[0] == "" || p[1] != "monitor" {
		return
	}
	if len(p) == 2 {
		return p[0], "config", "GET,HEAD,PUT"
	}
	if len(p) == 3 {
		switch p[2] {
		case "test", "run":
			return p[0], p[2], "POST"
		case "workloads", "series", "events", "health":
			return p[0], p[2], "GET,HEAD"
		}
	}
	return
}
func admitMonitor(h handler, w http.ResponseWriter, r *http.Request) (auth.Context, string, string, bool) {
	id, key, allow := matchMonitor(r.URL.EscapedPath())
	if key == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return auth.Context{}, "", "", false
	}
	pattern := "/api/v1/k8s/clusters/{id}/monitor"
	if key == "overview" {
		pattern = "/api/v1/k8s/monitor/overview"
	} else if key != "config" {
		pattern += "/" + key
	}
	telemetryrequest.SelectedRoute(r, pattern)
	if !methodAllowed(allow, r.Method) {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return auth.Context{}, "", "", false
	}
	a, ok := h.admit(w, r, pattern)
	if !ok {
		return auth.Context{}, "", "", false
	}
	id, e := url.PathUnescape(id)
	if e != nil || !utf8.ValidString(id) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
		return auth.Context{}, "", "", false
	}
	return a, id, key, true
}

func admitFleet(h handler, w http.ResponseWriter, r *http.Request) (auth.Context, string, bool) {
	const prefix = "/api/v1/k8s/monitor/fleet/"
	key, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
	switch key {
	case "filters", "table", "series", "series/batch", "events", "requests":
	default:
		ok = false
	}
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return auth.Context{}, "", false
	}
	telemetryrequest.SelectedRoute(r, prefix+key)
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET,HEAD")
		w.WriteHeader(405)
		return auth.Context{}, "", false
	}
	a, ok := h.admit(w, r, prefix+key)
	if !ok {
		return auth.Context{}, "", false
	}
	return a, key, true
}

func monitorQuery(w http.ResponseWriter, r *http.Request, texts, numbers, required []string) (map[string]*string, map[string]*uint32, bool) {
	str := map[string]*string{}
	nums := map[string]*uint32{}
	kinds := map[string]bool{}
	for _, k := range texts {
		kinds[k] = false
	}
	for _, k := range numbers {
		kinds[k] = true
	}
	seen := map[string]bool{}
	reject := func(message string) (map[string]*string, map[string]*uint32, bool) {
		httpjson.Text(w, 400, "Failed to deserialize query string: "+message)
		return nil, nil, false
	}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key = formComponent(key)
		number, known := kinds[key]
		if !known {
			continue
		}
		if seen[key] {
			return reject("duplicate field `" + key + "`")
		}
		seen[key] = true
		value = formComponent(value)
		if !number {
			str[key] = &value
			continue
		}
		n, e := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 32)
		if e != nil {
			why := "invalid digit found in string"
			if value == "" {
				why = "cannot parse integer from empty string"
			} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				why = "number too large to fit in target type"
			}
			return reject(key + ": " + why)
		}
		u := uint32(n)
		nums[key] = &u
	}
	for _, key := range required {
		if !seen[key] {
			return reject("missing field `" + key + "`")
		}
	}
	return str, nums, true
}

func readMonitorEventsQuery(w http.ResponseWriter, r *http.Request) (k8s.MonitorEventsQuery, bool) {
	q, nums, ok := monitorQuery(w, r, []string{"window", "class", "workload", "ns"}, []string{"limit"}, nil)
	return k8s.MonitorEventsQuery{Window: q["window"], Class: q["class"], Workload: q["workload"], NS: q["ns"], Limit: nums["limit"]}, ok
}
