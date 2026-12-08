package issueshttp

import (
	"encoding/json"
	"fmt"
	encodingunicode "golang.org/x/text/encoding/unicode"
	"io"
	"mime"
	"net/http"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/issues"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
)

func (h *Handler) registerProviders() {
	for _, p := range []string{"/issue/projects", "/issue/search", "/issue/my-work"} {
		h.add("GET", p, h.trackerListing)
	}
	h.add("POST", "/issue/{account_id}/issues", h.createIssue)
	h.add("GET", "/issue/{account_id}/{key}", withOperation("detail", h.issueRead))
	for _, suffix := range []string{"full", "devstatus", "transitions", "assignable", "editmeta"} {
		h.add("GET", "/issue/{account_id}/{key}/"+suffix, withOperation(suffix, h.issueRead))
	}
	h.add("GET", "/issue/{account_id}/{project_key}/issue-types", withOperation("types", h.issueRead))
	h.add("GET", "/issue/{account_id}/{key}/attachment/{attachment_id}", withOperation("attachment", h.issueRead))
	for _, c := range [][2]string{{"POST", "transitions"}, {"PUT", "assignee"}, {"POST", "comment"}, {"PUT", "fields"}, {"PUT", "description"}} {
		h.add(c[0], "/issue/{account_id}/{key}/"+c[1], h.issueWrite)
	}
	h.registerConfluence()
}

// Query<HashMap<String,String>> is forgiving form decoding and last-value-wins.
func issueParams(r *http.Request) map[string]string {
	out := map[string]string{}
	decode := func(s string) string {
		b := []byte(strings.ReplaceAll(s, "+", " "))
		raw := make([]byte, 0, len(b))
		hex := func(c byte) (byte, bool) {
			switch {
			case c >= '0' && c <= '9':
				return c - '0', true
			case c >= 'a' && c <= 'f':
				return c - 'a' + 10, true
			case c >= 'A' && c <= 'F':
				return c - 'A' + 10, true
			}
			return 0, false
		}
		for i := 0; i < len(b); i++ {
			if b[i] == '%' && i+2 < len(b) {
				a, ok := hex(b[i+1])
				c, ok2 := hex(b[i+2])
				if ok && ok2 {
					raw = append(raw, a*16+c)
					i += 2
					continue
				}
			}
			raw = append(raw, b[i])
		}
		decoded, _ := encodingunicode.UTF8.NewDecoder().Bytes(raw)
		return string(decoded)
	}
	for _, part := range strings.Split(r.URL.RawQuery, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		out[decode(k)] = decode(v)
	}
	return out
}
func queryU32(s string, fallback uint32) uint32 {
	if s == "" || strings.TrimSpace(s) != s || strings.HasPrefix(s, "-") {
		return fallback
	}
	n, e := strconv.ParseUint(strings.TrimPrefix(s, "+"), 10, 32)
	if e != nil {
		return fallback
	}
	return uint32(n)
}
func limitParam(p map[string]string, def uint32) uint32 {
	return queryU32(strings.TrimSpace(p["limit"]), def)
}
func optionalParam(p map[string]string, k string) *string {
	v, ok := p[k]
	if ok && v != "" {
		return &v
	}
	return nil
}
func (h *Handler) accountToken(r *http.Request, id string, a auth.Context) (issues.IssueAccount, string, error) {
	account, e := h.authorizedAccount(r, id, a)
	if e != nil {
		return account, "", e
	}
	token, ok, e := h.o.Secrets.Get(account.TokenRef)
	if e != nil {
		return account, "", e
	}
	if !ok {
		return account, "", invalid("token missing for issue account " + account.ID)
	}
	return account, token, nil
}
func (h *Handler) tracker(r *http.Request, id string, a auth.Context) (*issues.Tracker, error) {
	account, token, e := h.accountToken(r, id, a)
	if e != nil {
		return nil, e
	}
	if h.o.Clients != nil {
		return h.o.Clients.TrackerForAccount(account, token), nil
	}
	return issues.NewTrackerForAccount(account, token), nil
}
func queryAccount(p map[string]string) (string, error) {
	id, ok := p["account_id"]
	if !ok {
		return "", invalid("account_id query param required")
	}
	return id, nil
}
func (h *Handler) trackerListing(w http.ResponseWriter, r *http.Request, a auth.Context, _ map[string]string) {
	p := issueParams(r)
	id, e := queryAccount(p)
	if e != nil {
		problem(w, r, e)
		return
	}
	client, e := h.tracker(r, id, a)
	if e != nil {
		problem(w, r, e)
		return
	}
	var result any
	switch strings.TrimPrefix(r.URL.Path, "/api/v1/issue/") {
	case "projects":
		items, truncated, err := client.ListProjectsPaged(r.Context())
		e = err
		result = listing(items, truncated, wantsMeta(p))
	case "my-work":
		result, e = client.MyWork(r.Context())
	case "search":
		start, limit := queryU32(p["start_at"], 0), limitParam(p, 25)
		var raw *issues.RawQuery
		for _, entry := range []struct {
			k    string
			kind issues.RawQueryKind
		}{{"jql", issues.QueryJQL}, {"filter", issues.QueryLinearFilter}, {"query", issues.QueryNative}} {
			if q := strings.TrimSpace(p[entry.k]); q != "" {
				raw = &issues.RawQuery{Kind: entry.kind, Text: q}
				break
			}
		}
		if raw != nil {
			result, e = client.SearchRaw(r.Context(), *raw, start, limit)
		} else {
			result, e = client.Search(r.Context(), p["q"], optionalParam(p, "project"), start, limit)
		}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, result)
}
func (h *Handler) issueRead(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	client, e := h.tracker(r, p["account_id"], a)
	if e != nil {
		problem(w, r, e)
		return
	}
	key := p["key"]
	var result any
	switch {
	case p["_operation"] == "attachment":
		mime, data, err := client.AttachmentBytes(r.Context(), p["attachment_id"])
		if err != nil {
			problem(w, r, err)
			return
		}
		valid := true
		for _, b := range []byte(mime) {
			if b == '\r' || b == '\n' || b == 0 || b == 127 || (b < 32 && b != '\t') {
				valid = false
			}
		}
		if !valid {
			mime = "application/octet-stream"
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(200)
		if r.Method != "HEAD" {
			_, _ = w.Write(data)
		}
		return
	case p["_operation"] == "types":
		result, e = client.ListIssueTypes(r.Context(), p["project_key"])
	case p["_operation"] == "full":
		result, e = client.GetIssueFull(r.Context(), key)
	case p["_operation"] == "devstatus":
		params := issueParams(r)
		var id *string
		if s, ok := params["issueId"]; ok {
			id = &s
		}
		result, e = client.DevStatus(r.Context(), key, id)
	case p["_operation"] == "transitions":
		result, e = client.ListTransitions(r.Context(), key)
	case p["_operation"] == "assignable":
		result, e = client.ListAssignable(r.Context(), key)
	case p["_operation"] == "editmeta":
		result, e = client.Editmeta(r.Context(), key)
	default:
		result, e = client.GetIssue(r.Context(), key)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, result)
}

// Value bodies use the shared strict Value scanner, retaining duplicate-key
// replacement order. DTO bodies instead use their source struct schemas.
func valueBody(w http.ResponseWriter, r *http.Request) (any, bool) {
	media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if e != nil || !(media == "application/json" || strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json")) {
		httpjson.Text(w, 415, "Expected request with `Content-Type: application/json`")
		return nil, false
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if e != nil {
		httpjson.Text(w, 400, "Failed to buffer the request body: "+e.Error())
		return nil, false
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		httpjson.Text(w, 413, "Failed to buffer the request body: length limit exceeded")
		return nil, false
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		status, prefix := 400, "Failed to parse the request body as JSON: "
		if se, ok := e.(*serdejson.Error); ok && se.Category == serdejson.Data {
			status, prefix = 422, "Failed to deserialize the JSON body into the target type: "
		}
		httpjson.Text(w, status, prefix+e.Error())
		return nil, false
	}
	return v, true
}
func objectAt(v any, key string) (any, bool) {
	if o, ok := v.(*orderedjson.Object); ok {
		return o.Get(key)
	}
	return nil, false
}
func stringAt(v any, key string) (string, bool) {
	x, _ := objectAt(v, key)
	s, ok := x.(string)
	return s, ok
}
func (h *Handler) issueWrite(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	body, ok := valueBody(w, r)
	if !ok {
		return
	}
	suffix := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	field := map[string]string{"transitions": "transition_id", "assignee": "account_id", "comment": "body", "description": "body_md", "fields": "fields"}[suffix]
	var value any
	var text string
	var exists bool
	if suffix == "fields" {
		value, exists = objectAt(body, field)
	} else {
		text, exists = stringAt(body, field)
	}
	if !exists {
		problem(w, r, invalid(field+" is required"))
		return
	}
	if suffix == "fields" {
		if _, ok := value.(*orderedjson.Object); !ok {
			problem(w, r, invalid("fields must be an object"))
			return
		}
	}
	client, e := h.tracker(r, p["account_id"], a)
	if e != nil {
		problem(w, r, e)
		return
	}
	key := p["key"]
	var result any
	status := 204
	switch suffix {
	case "transitions":
		e = client.TransitionIssue(r.Context(), key, text)
	case "assignee":
		e = client.AssignIssue(r.Context(), key, text)
	case "comment":
		result, e = client.AddComment(r.Context(), key, text)
		status = 200
	case "fields":
		e = client.UpdateFields(r.Context(), key, value)
		if e == nil {
			result, e = client.GetIssueFull(r.Context(), key)
		}
		status = 200
	case "description":
		e = client.UpdateDescription(r.Context(), key, text)
		if e == nil {
			result, e = client.GetIssueFull(r.Context(), key)
		}
		status = 200
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	if status == 204 {
		w.WriteHeader(204)
	} else {
		write(w, r, status, result)
	}
}
func (h *Handler) createIssue(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	fields, ok := httpjson.Decode(w, r, issues.CreateIssueRequestSchema())
	if !ok {
		return
	}
	var req issues.CreateIssueReq
	for _, f := range []struct {
		k   string
		dst any
	}{{"project_key", &req.ProjectKey}, {"issue_type", &req.IssueType}, {"summary", &req.Summary}, {"description", &req.Description}, {"labels", &req.Labels}, {"priority", &req.Priority}, {"parent", &req.Parent}, {"epic", &req.Epic}} {
		if b, ok := fields[f.k]; ok {
			_ = json.Unmarshal(b, f.dst)
		}
	}
	if b, ok := fields["fields"]; ok {
		v, e := orderedjson.Decode(b)
		if e != nil {
			problem(w, r, e)
			return
		}
		req.Fields = v.(*orderedjson.Object)
	}
	if problems := issues.LocalProblems(req); len(problems) > 0 {
		problem(w, r, issues.ProblemsError(strings.TrimSpace(req.ProjectKey), strings.TrimSpace(req.IssueType), problems))
		return
	}
	client, e := h.tracker(r, p["account_id"], a)
	if e != nil {
		problem(w, r, e)
		return
	}
	resp, e := client.CreateIssueChecked(r.Context(), req)
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, resp)
}
func resolveBody(md, html *string, field string) (string, error) {
	if html != nil {
		h := strings.TrimSpace(*html)
		if h != "" {
			if e := issues.CheckWellFormed(h); e != nil {
				return "", invalid(fmt.Sprintf("%s: body_html is not well-formed XHTML (%s)", field, e))
			}
			return h, nil
		}
	}
	if md != nil {
		m := strings.TrimSpace(*md)
		if m != "" {
			return issues.MarkdownToStorage(m)
		}
	}
	return "", invalid(field + ": supply body_md (Markdown) or body_html (Confluence storage XHTML)")
}

func withOperation(op string, fn func(http.ResponseWriter, *http.Request, auth.Context, map[string]string)) func(http.ResponseWriter, *http.Request, auth.Context, map[string]string) {
	return func(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
		p["_operation"] = op
		fn(w, r, a, p)
	}
}
