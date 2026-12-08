// Package awsconsole owns HTTP admission for the native and plugin-only AWS Console editions.
package awsconsole

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
)

type Operation func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)
type Dispatch func(string, http.ResponseWriter, *http.Request, auth.Context, map[string]string)

type Options struct {
	Store   *state.Store
	Resolve func(*http.Request) (auth.Context, error)
	Guard   func(*http.Request, auth.Context, string) error
}

type Handler struct {
	o        Options
	dispatch Dispatch
}

func New(o Options, dispatch Dispatch) (*Handler, error) {
	if o.Store == nil || o.Resolve == nil || o.Guard == nil || dispatch == nil {
		return nil, errors.New("AWS Console admission requires state, authentication and a request guard")
	}
	return &Handler{o: o, dispatch: dispatch}, nil
}

func Match(pattern, path string) (map[string]string, bool) {
	want, actual := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(actual) {
		return nil, false
	}
	params := map[string]string{}
	for i, p := range want {
		if strings.HasPrefix(p, "{") {
			if actual[i] == "" {
				return nil, false
			}
			v, e := url.PathUnescape(actual[i])
			if e != nil {
				return nil, false
			}
			params[strings.Trim(p, "{}")] = v
		} else if p != actual[i] {
			return nil, false
		}
	}
	return params, true
}
func (h *Handler) Handles(r *http.Request) bool {
	for _, rt := range endpoints {
		if _, ok := Match(rt.Pattern, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	allow := []string{}
	for _, rt := range endpoints {
		params, ok := Match(rt.Pattern, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.Pattern)
		allow = append(allow, rt.Method)
		if r.Method != rt.Method && !(r.Method == "HEAD" && rt.Method == "GET") {
			continue
		}
		actor, e := h.o.Resolve(r)
		if e != nil {
			Problem(w, r, e)
			return
		}
		if actor.EffectiveUser.ID == "" {
			Problem(w, r, core.Error{Kind: core.Unauthorized})
			return
		}
		if actor.MCPOnly {
			Problem(w, r, Forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		if actor.Scope != nil {
			message := "share token is scoped to a single session"
			if actor.Scope.OTPPending {
				message = "share requires email-OTP verification"
			}
			Problem(w, r, Forbidden(message))
			return
		}
		human := actor.ManagedSessionID == nil && actor.MCPSessionID == nil
		read := r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS"
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		if !human && !read && (rt.Pattern == "/api/v1/aws/install" || rt.Pattern == "/api/v1/aws/accounts/{id}/eks/clusters/{name}/import-kubeconfig") {
			Problem(w, r, Forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
			return
		}
		if e = h.o.Guard(r, actor, rt.Pattern); e != nil {
			Problem(w, r, e)
			return
		}
		if e = h.feature(r, actor, rt.Pattern, params); e != nil {
			Problem(w, r, e)
			return
		}
		// Route matching retains malformed captured values so authentication
		// and outer admission run before source Axum Path<String> extraction.
		for _, segment := range strings.Split(rt.Pattern, "/") {
			if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
				key := strings.Trim(segment, "{}")
				if !utf8.ValidString(params[key]) {
					message := "Invalid URL: Invalid UTF-8 in `" + key + "`"
					if r.Method == "HEAD" {
						w.Header().Set("Content-Type", "text/plain; charset=utf-8")
						w.Header().Set("Content-Length", strconv.Itoa(len(message)))
						w.WriteHeader(400)
					} else {
						httpjson.Text(w, 400, message)
					}
					return
				}
			}
		}
		h.dispatch(rt.Operation, w, r, actor, params)
		return
	}
	if len(allow) > 0 {
		sort.Strings(allow)
		for _, m := range allow {
			if m == "GET" {
				allow = append(allow, "HEAD")
				break
			}
		}
		w.Header().Set("Allow", strings.Join(allow, ","))
		w.WriteHeader(405)
		return
	}
	Problem(w, r, core.Error{Kind: core.NotFound, Detail: "no such route: " + r.URL.EscapedPath()})
}
func WriteJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	b, e := json.Marshal(value)
	if e != nil {
		Problem(w, r, core.Error{Kind: core.Internal, Detail: "JSON encoding failed"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(b)
	}
}
func Problem(w http.ResponseWriter, r *http.Request, e error) {
	status, p := core.AsProblem(e)
	WriteJSON(w, r, status, p)
}
func Forbidden(s string) error { return core.Error{Kind: core.Forbidden, Detail: s} }
func (h *Handler) feature(r *http.Request, a auth.Context, pattern string, params map[string]string) error {
	if a.EffectiveUser.Disabled {
		return Forbidden("account disabled")
	}
	feature, need := routeFeature(r.Method, strings.TrimPrefix(pattern, "/api/v1"))
	if id := params["id"]; id != "" {
		p, e := access.NewResourceAccessRepo(h.o.Store).GetPolicy(r.Context(), access.AWSAccount, id)
		if e != nil {
			return e
		}
		if p.Mode == access.Enforced {
			need = access.View
		}
	}
	return access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), a.EffectiveUser, feature, need, fmt.Sprintf("requires %s:%s", feature, need))
}
func routeFeature(method, path string) (access.Feature, access.Capability) {
	get := method == "GET" || method == "HEAD" || method == "OPTIONS"
	if rest, ok := strings.CutPrefix(path, "/aws/accounts/{id}/"); ok {
		switch {
		case strings.HasPrefix(rest, "s3/"):
			write := !get && (strings.HasSuffix(rest, "/download-to") || strings.HasPrefix(rest, "s3/download-jobs/") && strings.HasSuffix(rest, "/cancel")) || method == "PUT" || method == "DELETE"
			if write {
				return access.AwsS3, access.Edit
			}
			return access.AwsS3, access.View
		case strings.HasPrefix(rest, "sqs/"):
			if !get {
				return access.AwsSqs, access.Edit
			}
			return access.AwsSqs, access.View
		case strings.HasPrefix(rest, "ec2/"):
			if !get {
				return access.AwsEc2, access.Edit
			}
			return access.AwsEc2, access.View
		case strings.HasPrefix(rest, "athena/"):
			if !get && !strings.HasSuffix(rest, "/cancel") {
				return access.AwsAthena, access.Edit
			}
			return access.AwsAthena, access.View
		case strings.HasPrefix(rest, "eks/"):
			if !get {
				return access.AwsEks, access.Edit
			}
			return access.AwsEks, access.View
		case strings.HasPrefix(rest, "rds/"):
			return access.AwsRds, access.View
		case rest == "login":
			return access.Aws, access.Edit
		default:
			return access.Aws, access.View
		}
	}
	if path == "/aws/install" || path == "/aws/discover" {
		return access.Aws, access.Admin
	}
	if (path == "/aws/accounts" || path == "/aws/accounts/{id}") && !get {
		return access.Aws, access.Admin
	}
	return access.Aws, access.View
}
