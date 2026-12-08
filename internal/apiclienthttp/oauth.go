package apiclienthttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/apiclient/oauth"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// OAuthOptions borrows the actual shared profile and OAuth owner. Callback is
// source-public state capability; other routes require the real host resolver.
type OAuthOptions struct {
	Store   *state.Store
	Service *oauth.Service
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
}
type oauthHandler struct{ o OAuthOptions }

func NewOAuth(o OAuthOptions) (http.Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Service == nil || !o.Service.UsesStore(o.Store) || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("OAuth HTTP requires actual shared state/service, authentication and policy")
	}
	p := reflect.ValueOf(o.Policy)
	switch p.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func, reflect.Chan, reflect.Slice:
		if p.IsNil() {
			return nil, errors.New("OAuth HTTP policy is nil")
		}
	}
	return &oauthHandler{o}, nil
}

type oauthRoute struct{ wid, id, op, pattern, allow string }

func oauthRouteFor(path string) oauthRoute {
	if path == "/api/v1/api-client/oauth2/callback" {
		return oauthRoute{op: "callback", pattern: "/api/v1/api-client/oauth2/callback", allow: "GET,HEAD"}
	}
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return oauthRoute{}
	}
	p := strings.Split(tail, "/")
	if len(p) < 4 || p[0] == "" || p[1] != "api-client" || p[2] != "oauth2" {
		return oauthRoute{}
	}
	if len(p) == 4 && (p[3] == "authorize" || p[3] == "token") {
		return oauthRoute{wid: p[0], op: p[3], pattern: "/api/v1/workspaces/{wid}/api-client/oauth2/" + p[3], allow: "POST"}
	}
	if len(p) == 5 && p[3] == "flows" && p[4] != "" {
		return oauthRoute{wid: p[0], id: p[4], op: "status", pattern: "/api/v1/workspaces/{wid}/api-client/oauth2/flows/{id}", allow: "GET,HEAD"}
	}
	return oauthRoute{}
}
func HandlesOAuth(path string) bool { return oauthRouteFor(path).pattern != "" }

type oauthHeadWriter struct{ http.ResponseWriter }

func (w oauthHeadWriter) Write(b []byte) (int, error) { return len(b), nil }
func (w oauthHeadWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func oauthJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		httpjson.Text(w, 500, "serialize OAuth response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func oauthProblem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	oauthJSON(w, r, status, p)
}
func oauthHTML(w http.ResponseWriter, r *http.Request, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(200)
	if r.Method != "HEAD" {
		_, _ = w.Write([]byte(body))
	}
}
func (h *oauthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = oauthHeadWriter{w}
	}
	rt := oauthRouteFor(r.URL.EscapedPath())
	if rt.pattern == "" {
		oauthProblem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, rt.pattern)
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		if m == r.Method {
			allowed = true
		}
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	if rt.op == "callback" {
		h.callback(w, r)
		return
	}
	a, e := h.o.Resolve(r)
	if e != nil {
		oauthProblem(w, r, e)
		return
	}
	if a.EffectiveUser.ID == "" {
		oauthProblem(w, r, core.Error{Kind: core.Unauthorized})
		return
	}
	if a.MCPOnly {
		oauthProblem(w, r, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"})
		return
	}
	if a.Scope != nil {
		msg := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			msg = "share requires email-OTP verification"
		}
		oauthProblem(w, r, core.Error{Kind: core.Forbidden, Detail: msg})
		return
	}
	if e = h.o.Policy.Authorize(r, a, rt.pattern); e != nil {
		oauthProblem(w, r, e)
		return
	}
	for _, p := range []struct {
		key   string
		value *string
	}{{"wid", &rt.wid}, {"id", &rt.id}} {
		v, e := url.PathUnescape(*p.value)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+p.key+"`")
			return
		}
		*p.value = v
	}
	if rt.op == "status" {
		reply, e := h.o.Service.Status(r.Context(), rt.wid, a.EffectiveUser, rt.id)
		if e != nil {
			oauthProblem(w, r, e)
			return
		}
		oauthJSON(w, r, 200, reply)
		return
	}
	fields, ok := httpjson.Decode(w, r, oauthRequestSchema(rt.op))
	if !ok {
		return
	}
	if rt.op == "authorize" {
		id := *httpjson.StringField(fields, "request_id")
		reply, e := h.o.Service.Start(r.Context(), rt.wid, a.EffectiveUser, id)
		if e != nil {
			oauthProblem(w, r, e)
			return
		}
		oauthJSON(w, r, 200, reply)
		return
	}
	raw, _ := json.Marshal(fields)
	var in oauth.TokenRequest
	if e = json.Unmarshal(raw, &in); e != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+e.Error())
		return
	}
	provenance := requestProvenance(r)
	agent := isAgentCredential(a, provenance)
	reply, e := h.o.Service.Token(r.Context(), rt.wid, a.EffectiveUser, agent, in)
	if e != nil {
		oauthProblem(w, r, e)
		return
	}
	oauthJSON(w, r, 200, reply)
}
func oauthRequestSchema(op string) httpjson.Schema {
	if op == "authorize" {
		return httpjson.Schema{Name: "StartReq", Fields: []httpjson.Field{{Name: "request_id", Kind: httpjson.String, Required: true}}}
	}
	return httpjson.Schema{Name: "OAuth2TokenReq", Fields: []httpjson.Field{{Name: "grant", Kind: httpjson.String, Required: true}, {Name: "token_url", Kind: httpjson.String, Required: true}, {Name: "client_id", Kind: httpjson.String, Default: true}, {Name: "client_secret", Kind: httpjson.Value, Nullable: true, Default: true}, {Name: "scope", Kind: httpjson.String, Default: true}, {Name: "username", Kind: httpjson.String, Default: true}, {Name: "password", Kind: httpjson.Value, Nullable: true, Default: true}, {Name: "refresh_token", Kind: httpjson.Value, Nullable: true, Default: true}, {Name: "confirm_new_host", Kind: httpjson.Bool, Default: true}}}
}
func (h *oauthHandler) callback(w http.ResponseWriter, r *http.Request) {
	query := map[string]string{}
	for _, p := range strings.Split(r.URL.RawQuery, "&") {
		if p == "" {
			continue
		}
		key, value, _ := strings.Cut(p, "=")
		key = oauthFormPart(key)
		if key != "state" && key != "code" && key != "error" {
			continue
		}
		if _, exists := query[key]; exists {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+key+"`")
			return
		}
		query[key] = oauthFormPart(value)
	}
	state, ok := query["state"]
	if !ok {
		httpjson.Text(w, 400, "Failed to deserialize query string: missing field `state`")
		return
	}
	var code, providerError *string
	if v, ok := query["code"]; ok {
		code = &v
	}
	if v, ok := query["error"]; ok {
		providerError = &v
	}
	done, claimed := h.o.Service.BeginCallback(state, code, providerError)
	if !claimed {
		oauthHTML(w, r, oauth.ExpiredHTML)
		return
	}
	select {
	case success := <-done:
		if success {
			oauthHTML(w, r, oauth.SuccessHTML)
		} else {
			oauthHTML(w, r, oauth.FailedHTML)
		}
	case <-r.Context().Done():
		return
	}
}
func oauthFormPart(s string) string {
	out := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			v, e := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if e == nil {
				out = append(out, byte(v))
				i += 2
			} else {
				out = append(out, s[i])
			}
		} else {
			out = append(out, s[i])
		}
	}
	return rustutf8.Lossy(out)
}
