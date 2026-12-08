package apiclienthttp

import (
	"errors"
	"net/http"
	"net/url"
	"otto/internal/apiclient"
	"otto/internal/apiclient/postmansync"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"reflect"
	"strings"
	"unicode/utf8"
)

// PostmanOptions borrows the same profile/repository and sync owner. The host
// resolver carries the central managed-credential policy before extraction.
type PostmanOptions struct {
	Store      *state.Store
	Repository *apiclient.Repository
	Service    *postmansync.Service
	Resolve    func(*http.Request) (auth.Context, error)
	Policy     Policy
}
type postmanHandler struct{ o PostmanOptions }

func NewPostman(o PostmanOptions) (http.Handler, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Repository == nil || o.Service == nil || !o.Service.UsesStore(o.Store) || !o.Service.UsesRepository(o.Repository) || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("Postman HTTP requires actual shared state/repository/service, authentication and policy")
	}
	p := reflect.ValueOf(o.Policy)
	switch p.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func, reflect.Chan, reflect.Slice:
		if p.IsNil() {
			return nil, errors.New("Postman HTTP policy is nil")
		}
	}
	return &postmanHandler{o}, nil
}

const postmanPattern = "/api/v1/workspaces/{wid}/api-client/postman/sync"

func postmanWorkspace(path string) (string, bool) {
	tail, ok := strings.CutPrefix(path, "/api/v1/workspaces/")
	if !ok {
		return "", false
	}
	p := strings.Split(tail, "/")
	if len(p) != 4 || p[0] == "" || p[1] != "api-client" || p[2] != "postman" || p[3] != "sync" {
		return "", false
	}
	return p[0], true
}
func HandlesPostman(path string) bool { _, ok := postmanWorkspace(path); return ok }
func (h *postmanHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	wid, ok := postmanWorkspace(r.URL.EscapedPath())
	if !ok {
		oauthProblem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
		return
	}
	telemetryrequest.SelectedRoute(r, postmanPattern)
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(405)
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
	if e = h.o.Policy.Authorize(r, a, postmanPattern); e != nil {
		oauthProblem(w, r, e)
		return
	}
	wid, e = url.PathUnescape(wid)
	if e != nil || !utf8.ValidString(wid) {
		httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `wid`")
		return
	}
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "PostmanSyncReq", Fields: []httpjson.Field{
		{Name: "api_key", Kind: httpjson.String, Nullable: true},
		{Name: "remember", Kind: httpjson.Bool, Default: true},
	}})
	if !ok {
		return
	}
	in := postmansync.Request{APIKey: httpjson.StringField(fields, "api_key")}
	if b := httpjson.BoolField(fields, "remember"); b != nil {
		in.Remember = *b
	}
	reply, e := h.o.Service.Sync(r.Context(), wid, a.EffectiveUser, in)
	if e != nil {
		oauthProblem(w, r, e)
		return
	}
	oauthJSON(w, r, 200, reply)
}
