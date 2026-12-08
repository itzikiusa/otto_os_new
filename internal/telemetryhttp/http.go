// Package telemetryhttp implements source root-only telemetry diagnostics.
// It borrows a real Service; construction never starts a process or worker.
package telemetryhttp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/settings"
	"otto/internal/telemetry"
	"otto/internal/telemetrycollector"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const SettingKey = "application_telemetry"

var configWrite sync.Mutex

type Options struct {
	Service  *telemetrycollector.Service
	Settings *settings.SettingsRepo
	Resolve  func(*http.Request) (auth.Context, error)
	Guard    func(*http.Request, auth.Context) error
}
type Handler struct{ o Options }

func New(o Options) (*Handler, error) {
	if o.Service == nil || o.Settings == nil || o.Resolve == nil || o.Guard == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "telemetry HTTP requires actual service, settings, authentication and host guard"}
	}
	return &Handler{o}, nil
}
func route(path string) (name, id, allow, pattern string) {
	switch path {
	case "/api/v1/telemetry/config":
		return "config", "", "GET,HEAD,PUT", "/api/v1/telemetry/config"
	case "/api/v1/telemetry/status", "/api/v1/telemetry/overview", "/api/v1/telemetry/suggestions":
		return strings.TrimPrefix(path, "/api/v1/telemetry/"), "", "GET,HEAD", path
	case "/api/v1/telemetry/analyze", "/api/v1/telemetry/ingest":
		return strings.TrimPrefix(path, "/api/v1/telemetry/"), "", "POST", path
	case "/api/v1/telemetry/profile":
		return "profile", "", "GET,HEAD,POST", "/api/v1/telemetry/profile"
	}
	parts := strings.Split(path, "/")
	if len(parts) == 6 && parts[1] == "api" && parts[2] == "v1" && parts[3] == "telemetry" && parts[4] == "traces" && parts[5] != "" {
		return "trace", parts[5], "GET,HEAD", "/api/v1/telemetry/traces/{id}"
	}
	if len(parts) == 7 && parts[1] == "api" && parts[2] == "v1" && parts[3] == "telemetry" && parts[4] == "suggestions" && parts[5] != "" && parts[6] == "dismiss" {
		return "dismiss", parts[5], "POST", "/api/v1/telemetry/suggestions/{id}/dismiss"
	}
	return
}
func Handles(path string) bool { name, _, _, _ := route(path); return name != "" }

type headWriter struct{ http.ResponseWriter }

func (w headWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w headWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func write(w http.ResponseWriter, r *http.Request, status int, v any) {
	raw, err := responseJSON(v)
	if err != nil {
		http.Error(w, "serialize telemetry response", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, p := core.AsProblem(err)
	write(w, r, status, p)
}
func upstream(w http.ResponseWriter, r *http.Request, err error) {
	problem(w, r, core.Error{Kind: core.Upstream, Detail: err.Error()})
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = headWriter{w}
	}
	name, id, allow, pattern := route(r.URL.EscapedPath())
	if name == "" {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, pattern)
	allowed := false
	for _, m := range strings.Split(allow, ",") {
		allowed = allowed || m == r.Method
	}
	if !allowed {
		w.Header().Set("Allow", allow)
		w.WriteHeader(405)
		return
	}
	actor, err := h.o.Resolve(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	if actor.EffectiveUser.ID == "" {
		problem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if err = h.o.Guard(r, actor); err != nil {
		problem(w, r, err)
		return
	}
	if id != "" {
		decoded, e := url.PathUnescape(id)
		if e != nil || !utf8.ValidString(decoded) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `id`")
			return
		}
		id = decoded
	}
	hours := uint32(24)
	if name == "overview" {
		var ok bool
		hours, ok = window(w, r)
		if !ok {
			return
		}
	}
	var cfg telemetry.Config
	var spans []telemetry.SpanRecord
	if name == "config" && r.Method == "PUT" {
		m, ok := httpjson.Decode(w, r, telemetry.ConfigRequestSchema())
		if !ok {
			return
		}
		raw, _ := json.Marshal(m)
		cfg, err = telemetry.DecodeConfig(raw)
		if err != nil {
			httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+err.Error())
			return
		}
	}
	if name == "ingest" {
		schema := telemetry.SpanRequestSchema()
		m, ok := httpjson.DecodeLimit(w, r, httpjson.Schema{Name: "Ingest", DenyUnknown: true, Fields: []httpjson.Field{{Name: "spans", Kind: httpjson.Array, Required: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &schema}}}}, 131072)
		if !ok {
			return
		}
		if err = json.Unmarshal(m["spans"], &spans); err != nil {
			httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+err.Error())
			return
		}
	}
	// Source CurrentUser/Query/Json extraction runs before the handler's
	// require_root check. Global credential policy already ran above.
	if !auth.RootAuthority(r.Context(), actor.EffectiveUser) {
		problem(w, r, auth.RootRefusal(r.Context()))
		return
	}
	switch name {
	case "config":
		if r.Method != "PUT" {
			write(w, r, 200, h.o.Service.Config())
			return
		}
		if err = cfg.Validate(); err != nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: err.Error()})
			return
		}
		configWrite.Lock()
		defer configWrite.Unlock()
		raw, e := json.Marshal(cfg)
		if e != nil {
			upstream(w, r, e)
			return
		}
		if err = h.o.Settings.Put(r.Context(), SettingKey, raw); err != nil {
			problem(w, r, err)
			return
		}
		if err = h.o.Service.Configure(r.Context(), cfg); err != nil {
			upstream(w, r, err)
			return
		}
		write(w, r, 200, cfg)
	case "status":
		write(w, r, 200, h.o.Service.Status())
	case "overview":
		v, e := h.o.Service.Overview(r.Context(), hours)
		if e != nil {
			upstream(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "suggestions":
		write(w, r, 200, h.o.Service.Suggestions())
	case "analyze":
		v, e := h.o.Service.Analyze(r.Context())
		if e != nil {
			upstream(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "dismiss":
		if err = h.o.Service.Dismiss(r.Context(), id); err != nil {
			upstream(w, r, err)
			return
		}
		w.WriteHeader(204)
	case "trace":
		v, e := h.o.Service.Trace(r.Context(), id)
		if e != nil {
			upstream(w, r, e)
			return
		}
		write(w, r, 200, v)
	case "profile":
		if r.Method == "POST" {
			v, e := h.o.Service.Profile(r.Context())
			if e != nil {
				upstream(w, r, e)
				return
			}
			write(w, r, 200, v)
		} else {
			write(w, r, 200, h.o.Service.LatestProfile())
		}
	case "ingest":
		if err = ValidateUI(spans); err != nil {
			problem(w, r, err)
			return
		}
		accepted := 0
		if h.o.Service.Enabled() {
			for _, span := range spans {
				if h.o.Service.TryRecordUI(span) {
					accepted++
				}
			}
		}
		write(w, r, 200, map[string]int{"accepted": accepted})
	}
}
func window(w http.ResponseWriter, r *http.Request) (uint32, bool) {
	out := uint32(24)
	seen := false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(pair, "=")
		if decodeForm(k) != "hours" {
			continue
		}
		if seen {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `hours`")
			return 0, false
		}
		seen = true
		v = decodeForm(v)
		text := strings.TrimPrefix(v, "+")
		n, e := strconv.ParseUint(text, 10, 32)
		if e != nil {
			detail := "invalid digit found in string"
			if text == "" {
				detail = "cannot parse integer from empty string"
			} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
				detail = "number too large to fit in target type"
			}
			httpjson.Text(w, 400, "Failed to deserialize query string: hours: "+detail)
			return 0, false
		}
		out = uint32(n)
	}
	return max(uint32(1), min(out, 720)), true
}
func decodeForm(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '+' {
			out.WriteByte(' ')
		} else if text[i] == '%' && i+2 < len(text) {
			if n, e := strconv.ParseUint(text[i+1:i+3], 16, 8); e == nil {
				out.WriteByte(byte(n))
				i += 2
			} else {
				out.WriteByte(text[i])
			}
		} else {
			out.WriteByte(text[i])
		}
	}
	return out.String()
}
func ValidateUI(spans []telemetry.SpanRecord) error {
	if len(spans) > 100 {
		return core.Error{Kind: core.Invalid, Detail: "A telemetry batch may contain at most 100 spans"}
	}
	for _, s := range spans {
		if e := s.Validate(); e != nil {
			return core.Error{Kind: core.Invalid, Detail: e.Error()}
		}
		if !has(uiNames, s.Name) || !has([]string{"client", "internal"}, s.Kind) || !has(uiComponents, s.Component) {
			return unsupportedUI()
		}
		if _, ok := s.Attributes["http.route"]; ok {
			return unsupportedUI()
		}
	}
	return nil
}
func has(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func unsupportedUI() error {
	return core.Error{Kind: core.Invalid, Detail: "Unsupported UI telemetry operation"}
}

var uiNames = []string{
	"ui.navigation", "ui.chunk", "ui.render", "ui.long_task", "ui.frame_delay",
	"http.client", "ui.request.queue", "ui.response.decode", "ui.thread.open",
	"ui.thread.send", "ui.highlight", "ui.ide.open", "ui.ide.inlay",
	"ui.ide.semantic_tokens", "ui.ide.lsp_connect", "ui.ide.tab_switch",
}
var uiComponents = []string{
	"agents", "threads", "ide", "workbench", "connections", "history", "assistant",
	"home", "git", "database", "api", "vault", "mission-control", "rooms",
	"workflows", "scheduled-tasks", "personal-agents", "loops", "swarm",
	"product", "design", "canvas", "browser", "run-with-otto", "mcp", "brokers",
	"kubernetes", "containers", "ci", "aws", "insights", "usage", "skills-eval",
	"proof", "settings", "walkthroughs", "plugin", "snip", "shell", "other",
}
