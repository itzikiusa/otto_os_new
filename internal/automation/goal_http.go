package automation

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/rustutf8"
	"otto/internal/usage/budget"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

type GoalHTTPOptions struct {
	Service *GoalService
	Budget  *budget.Service
	Resolve func(*http.Request) (auth.Context, error)
	Policy  GoalHTTPPolicy
}
type goalHTTP struct{ o GoalHTTPOptions }

func NewGoalHTTP(o GoalHTTPOptions) (http.Handler, error) {
	if o.Service == nil || o.Service.ctx == nil || o.Budget == nil || !o.Budget.UsesStore(o.Service.repo().store) || o.Resolve == nil || o.Policy == nil {
		return nil, errors.New("goal HTTP requires actual initialized service, selected-state budget, authentication and workspace policy")
	}
	v := reflect.ValueOf(o.Policy)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, errors.New("goal HTTP requires nonnil policy")
	}
	return &goalHTTP{o}, nil
}

type goalRoute struct{ kind, pattern, allow, ws, id, criterion, question, idx, agent string }

func matchGoalRoute(path string) goalRoute {
	p := strings.Split(path, "/")
	if len(p) < 5 || p[0] != "" || p[1] != "api" || p[2] != "v1" {
		return goalRoute{}
	}
	for _, s := range p[3:] {
		if s == "" {
			return goalRoute{}
		}
	}
	if (len(p) == 6 || len(p) == 7) && p[3] == "workspaces" && p[5] == "goal-loops" {
		r := goalRoute{kind: "collection", pattern: "/api/v1/workspaces/{id}/goal-loops", allow: "GET,HEAD,POST", ws: p[4]}
		if len(p) == 7 {
			if p[6] != "define" {
				return goalRoute{}
			}
			r.kind = "define"
			r.pattern += "/define"
			r.allow = "POST"
		}
		return r
	}
	if p[3] != "goal-loops" {
		return goalRoute{}
	}
	r := goalRoute{id: p[4], pattern: "/api/v1/goal-loops/{id}"}
	switch len(p) {
	case 5:
		r.kind = "loop"
		r.allow = "GET,HEAD,PATCH,DELETE"
	case 6:
		if p[5] != "start" && p[5] != "pause" && p[5] != "resume" && p[5] != "stop" {
			return goalRoute{}
		}
		r.kind = p[5]
		r.pattern += "/" + p[5]
		r.allow = "POST"
	case 7:
		if p[5] != "iterations" {
			return goalRoute{}
		}
		r.kind = "iteration"
		r.idx = p[6]
		r.pattern += "/iterations/{idx}"
		r.allow = "GET,HEAD"
	case 8:
		if p[5] == "criteria" && p[7] == "verify" {
			r.kind = "verify"
			r.criterion = p[6]
			r.pattern += "/criteria/{criterion}/verify"
		} else if p[5] == "questions" && p[7] == "answer" {
			r.kind = "answer"
			r.question = p[6]
			r.pattern += "/questions/{question}/answer"
		} else {
			return goalRoute{}
		}
		r.allow = "POST"
	case 10:
		if p[5] != "iterations" || p[7] != "agents" || p[9] != "retry" {
			return goalRoute{}
		}
		r.kind = "retry"
		r.idx = p[6]
		r.agent = p[8]
		r.pattern += "/iterations/{idx}/agents/{agent}/retry"
		r.allow = "POST"
	default:
		return goalRoute{}
	}
	return r
}
func (h *goalHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == "HEAD" {
		w = scheduledHeadWriter{w}
	}
	rt := matchGoalRoute(r.URL.EscapedPath())
	if rt.kind == "" {
		w.WriteHeader(404)
		return
	}
	allowed := false
	for _, m := range strings.Split(rt.allow, ",") {
		allowed = allowed || r.Method == m
	}
	if !allowed {
		w.Header().Set("Allow", rt.allow)
		w.WriteHeader(405)
		return
	}
	a, e := h.o.Resolve(r)
	if e == nil && a.EffectiveUser.ID == "" {
		e = core.Error{Kind: core.Unauthorized}
	}
	if e == nil && a.MCPOnly {
		e = core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	if e == nil {
		e = h.o.Policy.Authorize(r, a, rt.pattern)
	}
	if e == nil {
		e = scheduledScopeError(a)
	}
	if e != nil {
		scheduledProblem(w, r, e)
		return
	}
	for _, field := range []struct {
		name string
		v    *string
	}{{"id", &rt.ws}, {"id", &rt.id}, {"criterion", &rt.criterion}, {"question", &rt.question}, {"idx", &rt.idx}, {"agent", &rt.agent}} {
		if *field.v == "" {
			continue
		}
		v, e := url.PathUnescape(*field.v)
		if e != nil || !utf8.ValidString(v) {
			httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+field.name+"`")
			return
		}
		*field.v = v
	}
	var idx uint32
	var agent uint
	if rt.kind == "iteration" || rt.kind == "retry" {
		v, ok := goalPathNumber(w, rt.idx, "idx", 32)
		if !ok {
			return
		}
		idx = uint32(v)
	}
	if rt.kind == "retry" {
		v, ok := goalPathNumber(w, rt.agent, "agent", strconv.IntSize)
		if !ok {
			return
		}
		agent = uint(v)
	}
	summary := false
	if rt.kind == "loop" && (r.Method == "GET" || r.Method == "HEAD") {
		var ok bool
		summary, ok = goalSummaryQuery(w, r)
		if !ok {
			return
		}
	}
	var schema *httpjson.Schema
	switch {
	case rt.kind == "collection" && r.Method == "POST":
		v := goalCreateSchema()
		schema = &v
	case rt.kind == "define":
		v := goalDefineSchema()
		schema = &v
	case rt.kind == "loop" && r.Method == "PATCH":
		v := goalPatchSchema()
		schema = &v
	case rt.kind == "verify":
		v := httpjson.Schema{Name: "VerifyGoalCriterionReq", Fields: []httpjson.Field{{Name: "evidence", Kind: httpjson.String, Required: true}}}
		schema = &v
	case rt.kind == "answer":
		v := httpjson.Schema{Name: "AnswerGoalQuestionReq", Fields: []httpjson.Field{{Name: "answer", Kind: httpjson.String, Required: true}}}
		schema = &v
	}
	var body map[string]json.RawMessage
	if schema != nil {
		var ok bool
		body, ok = httpjson.Decode(w, r, *schema)
		if !ok {
			return
		}
	}
	if e = h.handle(w, r, a, rt, body, summary, idx, agent); e != nil {
		scheduledProblem(w, r, e)
	}
}
func goalPathNumber(w http.ResponseWriter, raw, name string, bits int) (uint64, bool) {
	value, e := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, bits)
	if e != nil {
		index, label := "1", "u32"
		if name == "agent" {
			index, label = "2", "usize"
		}
		httpjson.Text(w, 400, "Invalid URL: Cannot parse value at index "+index+" with value `"+raw+"` to a `"+label+"`")
		return 0, false
	}
	return value, true
}
func goalSummaryQuery(w http.ResponseWriter, r *http.Request) (bool, bool) {
	found, result := false, false
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		key, value, _ := strings.Cut(pair, "=")
		key = goalForm(key)
		if key != "summary" {
			continue
		}
		if found {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `summary`")
			return false, false
		}
		found = true
		value = goalForm(value)
		if value != "true" && value != "false" {
			httpjson.Text(w, 400, "Failed to deserialize query string: summary: provided string was not `true` or `false`")
			return false, false
		}
		result = value == "true"
	}
	return result, true
}
func goalForm(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '+' {
			b.WriteByte(' ')
		} else if raw[i] == '%' && i+2 < len(raw) {
			v, e := strconv.ParseUint(raw[i+1:i+3], 16, 8)
			if e == nil {
				b.WriteByte(byte(v))
				i += 2
			} else {
				b.WriteByte(raw[i])
			}
		} else {
			b.WriteByte(raw[i])
		}
	}
	return rustutf8.Lossy([]byte(b.String()))
}
func (h *goalHTTP) budget(ctx context.Context, ws string) error {
	v := h.o.Budget.CheckBudget(ctx, ws, "")
	if !v.Blocked {
		return nil
	}
	reason := "cap reached"
	if v.Reason != nil {
		reason = *v.Reason
	}
	return invalidTask("Budget exceeded: " + reason)
}
