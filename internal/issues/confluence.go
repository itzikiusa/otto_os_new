package issues

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

type ConfluenceSpace struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}
type ConfluencePageSummary struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	SpaceKey string `json:"space_key"`
	URL      string `json:"url"`
}
type ConfluencePage struct {
	ID, Title, BodyStorage string
	Version                int64
	SpaceKey, URL          string
}
type PageComment struct {
	ID      string `json:"id"`
	Author  string `json:"author"`
	BodyMD  string `json:"body_md"`
	Created string `json:"created"`
}
type CommentRef struct {
	ID  string  `json:"id"`
	URL *string `json:"url"`
}
type ConfluencePageResp struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	SpaceKey string `json:"space_key"`
	URL      string `json:"url"`
	Version  int64  `json:"version"`
	BodyMD   string `json:"body_md"`
}
type PageWriteResp struct {
	ConfluencePageResp
	Verification IssueVerification `json:"verification"`
}
type CommentWriteResp struct {
	CommentRef
	Verification IssueVerification `json:"verification"`
}
type ConfluenceClient struct{ t *atlassianTransport }

func NewConfluenceClient(siteBase, email, token string) *ConfluenceClient {
	return newConfluenceClientWithClients(siteBase, email, token, issueClients)
}
func newConfluenceClientWithClients(siteBase, email, token string, clients *ClientPool) *ConfluenceClient {
	base := strings.TrimRight(siteBase, "/")
	base = strings.TrimSuffix(base, "/wiki")
	base = strings.TrimRight(base, "/")
	return &ConfluenceClient{newAtlassianTransportWithClients("confluence", base, email, token, clients)}
}
func RequireConfluence(account IssueAccount) error {
	if account.Provider == Linear {
		return invalid(fmt.Sprintf("account \"%s\" is a Linear account — Confluence needs a Jira (Atlassian) account", account.Label))
	}
	return nil
}
func ConfluenceForAccount(account IssueAccount, token string) (*ConfluenceClient, error) {
	if e := RequireConfluence(account); e != nil {
		return nil, e
	}
	return NewConfluenceClient(account.BaseURL, account.Email, token), nil
}
func (c *ConfluenceClient) api(path string) string { return c.t.base + "/wiki/rest/api" + path }
func (c *ConfluenceClient) nextLink(body any) string {
	next := issueStringAt(body, "_links", "next")
	if strings.HasPrefix(next, "http://") || strings.HasPrefix(next, "https://") {
		if rest, ok := strings.CutPrefix(next, c.t.base); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			return next
		}
		return ""
	}
	if strings.HasPrefix(next, "/wiki/") {
		return c.t.base + next
	}
	if strings.HasPrefix(next, "/") {
		return c.t.base + "/wiki" + next
	}
	return ""
}
func issueQuery(raw string, query url.Values) string {
	if len(query) == 0 {
		return raw
	}
	sep := "?"
	if strings.Contains(raw, "?") {
		sep = "&"
	}
	return raw + sep + query.Encode()
}
func issueJSON(raw []byte) (any, error) { return orderedjson.Decode(raw) }

func issueResponseJSON(resp *http.Response, what string) (any, error) {
	defer resp.Body.Close()
	raw, e := io.ReadAll(resp.Body)
	if e == nil {
		var value any
		value, e = issueJSON(raw)
		if e == nil {
			return value, nil
		}
	}
	return nil, core.Error{Kind: core.Upstream, Detail: what + " parse: " + e.Error()}
}
func (c *ConfluenceClient) requestJSON(ctx context.Context, method, target string, payload any, what string) (any, error) {
	var raw []byte
	headers := http.Header{"Accept": []string{"application/json"}}
	if payload != nil {
		var e error
		raw, e = json.Marshal(payload)
		if e != nil {
			return nil, core.Error{Kind: core.Upstream, Detail: what + " request: " + e.Error()}
		}
		headers.Set("Content-Type", "application/json")
	}
	resp, e := c.t.send(ctx, method, target, raw, headers, what)
	if e != nil {
		return nil, e
	}
	return issueResponseJSON(resp, what)
}
func (c *ConfluenceClient) getPagesUntil(ctx context.Context, target string, query url.Values, maxPages int, enough uint64, what string) ([]any, bool, error) {
	if e := c.t.ensureTLS(); e != nil {
		return nil, false, e
	}
	all := []any{}
	next := ""
	for i := 0; i < maxPages; i++ {
		requestURL := next
		if requestURL == "" {
			requestURL = issueQuery(target, query)
		}
		body, e := c.requestJSON(ctx, "GET", requestURL, nil, "confluence "+what)
		if e != nil {
			return nil, false, e
		}
		page, _ := issueValueAt(body, "results").([]any)
		all = append(all, page...)
		next = c.nextLink(body)
		if len(page) == 0 || next == "" || uint64(len(all)) >= enough {
			break
		}
	}
	if next != "" && uint64(len(all)) < enough {
		slog.Warn("confluence: listing TRUNCATED at the page cap — later results are not shown", "what", what, "max_pages", maxPages, "fetched", len(all))
	}
	return all, next != "", nil
}
func (c *ConfluenceClient) GetPage(ctx context.Context, id string) (ConfluencePage, error) {
	resp, e := c.t.send(ctx, "GET", issueQuery(c.api("/content/"+pathSeg(id)), url.Values{"expand": {"body.storage,version,space"}}), nil, http.Header{"Accept": {"application/json"}}, "confluence get_page "+id)
	if e != nil {
		return ConfluencePage{}, e
	}
	body, e := issueResponseJSON(resp, "confluence get_page")
	if e != nil {
		return ConfluencePage{}, e
	}
	return parseConfluencePage(c.t.base, body), nil
}

func pageURL(site string, body any, space, id string) string {
	base, web := issueStringAt(body, "_links", "base"), issueStringAt(body, "_links", "webui")
	if base != "" && web != "" {
		return strings.TrimRight(base, "/") + web
	}
	if web != "" {
		return site + "/wiki" + web
	}
	return site + "/wiki/spaces/" + space + "/pages/" + id
}
func parseConfluencePage(site string, body any) ConfluencePage {
	id, title := issueStringAt(body, "id"), issueStringAt(body, "title")
	space := issueStringAt(body, "space", "key")
	version, ok := issueInt64(issueValueAt(body, "version", "number"))
	if !ok {
		version = 1
	}
	return ConfluencePage{ID: id, Title: title, BodyStorage: issueStringAt(body, "body", "storage", "value"), Version: version, SpaceKey: space, URL: pageURL(site, body, space, id)}
}
func confluenceStorageBody(body string) any {
	return map[string]any{"storage": map[string]any{"value": body, "representation": "storage"}}
}
func (c *ConfluenceClient) CreatePage(ctx context.Context, spaceKey, title, bodyStorage string, parentID *string) (ConfluencePage, error) {
	payload := map[string]any{"type": "page", "title": title, "space": map[string]any{"key": spaceKey}, "body": confluenceStorageBody(bodyStorage)}
	if parentID != nil {
		payload["ancestors"] = []any{map[string]any{"id": *parentID}}
	}
	body, e := c.requestJSON(ctx, "POST", c.api("/content"), payload, "confluence create_page")
	if e != nil {
		return ConfluencePage{}, e
	}
	page := parseConfluencePage(c.t.base, body)
	c.setFullWidth(ctx, page.ID)
	return page, nil
}
func (c *ConfluenceClient) setFullWidth(ctx context.Context, id string) {
	for _, key := range []string{"content-appearance-published", "content-appearance-draft"} {
		raw, _ := json.Marshal(map[string]any{"key": key, "value": "full-width"})
		resp, e := c.t.sendRaw(ctx, "POST", c.api("/content/"+pathSeg(id)+"/property"), raw, http.Header{"Content-Type": {"application/json"}}, "confluence set full width")
		if e == nil {
			resp.Body.Close()
		}
	}
}
func (c *ConfluenceClient) UpdatePage(ctx context.Context, id, title, bodyStorage string, version int64) (ConfluencePage, error) {
	raw, _ := json.Marshal(map[string]any{"version": map[string]any{"number": version + 1}, "type": "page", "title": title, "body": confluenceStorageBody(bodyStorage)})
	resp, e := c.t.sendRaw(ctx, "PUT", c.api("/content/"+pathSeg(id)), raw, http.Header{"Accept": {"application/json"}, "Content-Type": {"application/json"}}, "confluence update_page")
	if e != nil {
		return ConfluencePage{}, e
	}
	if resp.StatusCode == 409 {
		defer resp.Body.Close()
		raw, e := io.ReadAll(resp.Body)
		if e != nil {
			raw = nil
		}
		return ConfluencePage{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("confluence page %s was changed by someone else — re-read it and re-apply the edit (%s)", id, issueSnippet(issueLossyText(raw)))}
	}
	resp, e = c.t.check(resp, "confluence update_page "+id)
	if e != nil {
		return ConfluencePage{}, e
	}
	body, e := issueResponseJSON(resp, "confluence update_page")
	if e != nil {
		return ConfluencePage{}, e
	}
	return parseConfluencePage(c.t.base, body), nil
}
func (c *ConfluenceClient) AddComment(ctx context.Context, pageID, storage string) (CommentRef, error) {
	body, e := c.requestJSON(ctx, "POST", c.api("/content"), map[string]any{"type": "comment", "container": map[string]any{"id": pageID, "type": "page"}, "body": confluenceStorageBody(storage)}, "confluence add_comment page "+pageID)
	if e != nil {
		return CommentRef{}, e
	}
	var link *string
	if s, ok := issueValueAt(body, "_links", "self").(string); ok {
		link = &s
	}
	return CommentRef{issueStringAt(body, "id"), link}, nil
}
func (c *ConfluenceClient) ListSpaces(ctx context.Context) ([]ConfluenceSpace, error) {
	spaces, _, e := c.ListSpacesPaged(ctx)
	return spaces, e
}
func (c *ConfluenceClient) ListSpacesPaged(ctx context.Context) ([]ConfluenceSpace, bool, error) {
	all, truncated, e := c.getPagesUntil(ctx, c.api("/space"), url.Values{"limit": {"200"}, "status": {"current"}}, 20, ^uint64(0), "list_spaces")
	if e != nil {
		return nil, false, e
	}
	out := []ConfluenceSpace{}
	for _, s := range all {
		key, name := issueStringAt(s, "key"), issueStringAt(s, "name")
		if key != "" || name != "" {
			out = append(out, ConfluenceSpace{key, name})
		}
	}
	return out, truncated, nil
}
func (c *ConfluenceClient) SearchPages(ctx context.Context, space *string, query string) ([]ConfluencePageSummary, error) {
	return c.SearchCQL(ctx, BuildPageCQL(space, query), space, 0, 25)
}
func (c *ConfluenceClient) SearchCQL(ctx context.Context, cql string, spaceHint *string, start, limit uint32) ([]ConfluencePageSummary, error) {
	limit = max(1, min(limit, 100))
	var results []any
	if start == 0 {
		body, e := c.requestJSON(ctx, "GET", issueQuery(c.api("/content/search"), url.Values{"cql": {cql}, "limit": {strconv.FormatUint(uint64(limit), 10)}, "expand": {"space"}}), nil, "confluence search_pages")
		if e != nil {
			return nil, e
		}
		results, _ = issueValueAt(body, "results").([]any)
	} else {
		want := min(uint64(start)+uint64(limit), uint64(^uint32(0)))
		all, _, e := c.getPagesUntil(ctx, c.api("/content/search"), url.Values{"cql": {cql}, "limit": {"100"}, "expand": {"space"}}, 10, want, "search_pages")
		if e != nil {
			return nil, e
		}
		from := min(uint64(start), uint64(len(all)))
		end := min(from+uint64(limit), uint64(len(all)))
		results = all[from:end]
	}
	out := []ConfluencePageSummary{}
	for _, p := range results {
		id, title := issueStringAt(p, "id"), issueStringAt(p, "title")
		sk, ok := issueValueAt(p, "space", "key").(string)
		if !ok && spaceHint != nil {
			sk = *spaceHint
		}
		out = append(out, ConfluencePageSummary{id, title, sk, pageURL(c.t.base, p, sk, id)})
	}
	return out, nil
}
func (c *ConfluenceClient) ListComments(ctx context.Context, pageID string) ([]PageComment, error) {
	return c.walkComments(ctx, pageID, nil)
}
func (c *ConfluenceClient) ListCommentsSince(ctx context.Context, pageID, since string) ([]PageComment, error) {
	return c.walkComments(ctx, pageID, &since)
}
func (c *ConfluenceClient) walkComments(ctx context.Context, pageID string, since *string) ([]PageComment, error) {
	all, _, e := c.getPagesUntil(ctx, c.api("/content/"+pathSeg(pageID)+"/child/comment"), url.Values{"expand": {"body.storage,version,history"}, "limit": {"100"}}, 40, ^uint64(0), "list_comments page "+pageID)
	if e != nil {
		return nil, e
	}
	comments := []PageComment{}
	for _, v := range all {
		created := issueStringAt(v, "history", "createdDate")
		if since != nil && CmpCreated(created, *since) < 0 {
			continue
		}
		comments = append(comments, PageComment{issueStringAt(v, "id"), issueStringAt(v, "history", "createdBy", "displayName"), StorageToMarkdown(issueStringAt(v, "body", "storage", "value")), created})
	}
	return comments, nil
}
func (c *ConfluenceClient) readBack(ctx context.Context, id, expand string) (any, error) {
	if e := c.t.ensureTLS(); e != nil {
		return nil, e
	}
	resp, e := c.t.directRaw(ctx, "GET", issueQuery(c.api("/content/"+pathSeg(id)), url.Values{"expand": {expand}}), nil, http.Header{"Accept": {"application/json"}})
	if e != nil {
		return nil, fmt.Errorf("request failed: %v", e)
	}
	defer resp.Body.Close()
	raw, e := io.ReadAll(resp.Body)
	if e != nil {
		raw = nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		r := []rune(issueLossyText(raw))
		if len(r) > 300 {
			r = r[:300]
		}
		return nil, fmt.Errorf("answered %s: %s", issueStatus(resp.StatusCode), string(r))
	}
	body, e := issueJSON([]byte(issueLossyText(raw)))
	if e != nil {
		return nil, fmt.Errorf("unreadable JSON: %v", e)
	}
	return body, nil
}
func (c *ConfluenceClient) VerifyPage(ctx context.Context, id string, exp PageExpect) IssueVerification {
	body, e := c.readBack(ctx, id, "body.storage,version,space,ancestors")
	if e != nil {
		return VerificationFromChecks([]VerificationCheck{verificationCheck("read_back", false, "the page was written but reading it back "+e.Error())})
	}
	return VerificationFromChecks(comparePage(exp, body))
}
func (c *ConfluenceClient) VerifyComment(ctx context.Context, commentID, pageID, storage string) IssueVerification {
	body, e := c.readBack(ctx, commentID, "body.storage,container")
	if e != nil {
		return VerificationFromChecks([]VerificationCheck{verificationCheck("read_back", false, "the comment was posted but reading it back "+e.Error())})
	}
	return VerificationFromChecks(compareComment(pageID, storage, body))
}
func pathSeg(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.~", rune(c)) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	s = b.String()
	if s == "." || s == ".." {
		s = strings.ReplaceAll(s, ".", "%2E")
	}
	return s
}
func CmpCreated(a, b string) int {
	parse := func(s string) (chronotime.Time, error) {
		t, e := chronotime.ParseRFC3339(s)
		if e == nil {
			return t, nil
		}
		n := len(s)
		if n >= 5 && (s[n-5] == '+' || s[n-5] == '-') {
			return chronotime.ParseRFC3339(s[:n-2] + ":" + s[n-2:])
		}
		return t, e
	}
	x, e1 := parse(a)
	y, e2 := parse(b)
	if e1 == nil && e2 == nil {
		return x.Compare(y)
	}
	return strings.Compare(a, b)
}
