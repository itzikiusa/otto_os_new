package browserhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"log/slog"
	"net/http"
	"os"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmodel"
	"otto/internal/telemetryrequest"
	"otto/internal/vault"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type AssistSessions interface {
	Get(context.Context, string) (sessionmodel.Session, error)
	HumanInput(context.Context, string, string, bool, bool, []byte) error
	KillSession(context.Context, string) error
}
type SummaryTurns interface {
	RunSessionTurn(context.Context, workspaces.Workspace, identity.User, agentrun.TurnRequest) (agentrun.TurnResult, error)
}
type AssistProviders interface {
	ResolveOrFallback(context.Context, *workspaces.Workspace, *string, string) string
}
type AssistTrust interface{ Ensure(string, string) error }
type AssistVault interface {
	WriteNote(context.Context, string, int64, string, string, *string) (vault.NoteMeta, error)
}
type AssistLogin interface {
	Login(context.Context, string, string, string) (browser.LoginResult, error)
}
type AssistOptions struct {
	Reader    Options
	Sessions  AssistSessions
	Turns     SummaryTurns
	Providers AssistProviders
	Trust     AssistTrust
	Vault     AssistVault
	Login     AssistLogin
	DataDir   string
	Throttle  *LoginThrottle
	Tickets   *ProxyTickets
}
type AssistHandler struct {
	o      AssistOptions
	base   *Handler
	routes []route
}

func NewAssistRoutes(o AssistOptions) (*AssistHandler, error) {
	if nilDependency(o.Sessions) || nilDependency(o.Turns) || nilDependency(o.Providers) || nilDependency(o.Trust) || nilDependency(o.Vault) || nilDependency(o.Login) || !filepath.IsAbs(o.DataDir) || o.Tickets == nil {
		return nil, errors.New("browser assist requires owned sessions, turns, provider/trust/vault/login bridges, absolute data directory and shared proxy tickets")
	}
	base, e := NewReaderRoutes(o.Reader)
	if e != nil {
		return nil, e
	}
	if o.Throttle == nil {
		o.Throttle = processBrowserLoginThrottle
	}
	h := &AssistHandler{o: o, base: base}
	for _, rt := range []route{{"POST", "/workspaces/{wid}/browser/annotations/{id}/send", "send"}, {"POST", "/workspaces/{wid}/browser/ask", "ask"}, {"POST", "/workspaces/{wid}/browser/summarize", "summarize"}, {"POST", "/workspaces/{wid}/browser/vault-save", "vault"}, {"POST", "/workspaces/{wid}/browser/login", "login"}, {"POST", "/browser/proxy-ticket", "ticket"}} {
		rt.path = "/api/v1" + rt.path
		h.routes = append(h.routes, rt)
	}
	return h, nil
}
func (h *AssistHandler) Handles(r *http.Request) bool {
	for _, rt := range h.routes {
		if _, ok := match(rt.path, r.URL.EscapedPath()); ok {
			return true
		}
	}
	return false
}
func (h *AssistHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for _, rt := range h.routes {
		p, ok := match(rt.path, r.URL.EscapedPath())
		if !ok {
			continue
		}
		telemetryrequest.SelectedRoute(r, rt.path)
		a, ok := h.base.admit(w, r, rt)
		if !ok {
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(405)
			return
		}
		for key, v := range p {
			if !utf8.ValidString(v) {
				httpjson.Text(w, 400, "Invalid URL: Invalid UTF-8 in `"+key+"`")
				return
			}
		}
		h.dispatch(w, r, a, rt.action, p)
		return
	}
	w.WriteHeader(404)
}
func (h *AssistHandler) dispatch(w http.ResponseWriter, r *http.Request, a auth.Context, action string, p map[string]string) {
	ctx := r.Context()
	wid := p["wid"]
	var fields []httpjson.Field
	name := ""
	switch action {
	case "send":
		name = "SendAnnotationReq"
		fields = []httpjson.Field{required("session_id")}
	case "ask":
		name = "AskReq"
		fields = []httpjson.Field{required("session_id"), required("url"), required("text"), {Name: "annotation_ids", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.String}}}
	case "summarize":
		name = "SummarizeReq"
		fields = []httpjson.Field{required("url")}
	case "vault":
		name = "VaultSaveReq"
		fields = []httpjson.Field{required("url"), {Name: "vault_id", Kind: httpjson.Int64, Required: true}, defaultOptional("summary")}
	case "login":
		name = "LoginCredentialReq"
		fields = []httpjson.Field{required("domain")}
	case "ticket":
		name = "ProxyTicketReq"
		fields = []httpjson.Field{required("url")}
	}
	body, ok := jsonBody(w, r, name, fields...)
	if !ok {
		return
	}
	// Axum extracts and validates the request body before entering the handler.
	if action != "ticket" && !h.base.workspace(w, r, a, wid, auth.Editor) {
		return
	}
	var value any
	var e error
	switch action {
	case "send":
		e = h.send(ctx, a, wid, p["id"], stringValue(body, "session_id"), r)
	case "ask":
		var marks []string
		_ = json.Unmarshal(body["annotation_ids"], &marks)
		e = h.ask(ctx, a, wid, stringValue(body, "session_id"), stringValue(body, "url"), stringValue(body, "text"), marks, r)
	case "summarize":
		value, e = h.summarize(ctx, a, wid, stringValue(body, "url"))
	case "vault":
		var id int64
		_ = json.Unmarshal(body["vault_id"], &id)
		value, e = h.saveVault(ctx, wid, stringValue(body, "url"), id, httpjson.StringField(body, "summary"))
	case "login":
		value, e = h.login(ctx, wid, stringValue(body, "domain"))
		if errors.Is(e, errLoginThrottled) {
			w.Header().Set("Retry-After", "60")
			write(w, r, 429, core.Problem{Code: "too_many_requests", Message: "too many browser_login attempts for this domain; try again shortly"})
			return
		}
	case "ticket":
		url := strings.TrimSpace(stringValue(body, "url"))
		parsed, parseErr := whatwg.Parse(url)
		if parseErr != nil || parsed == nil || (parsed.Scheme() != "http" && parsed.Scheme() != "https") {
			e = invalid("url must be an absolute http(s) URL")
			break
		}
		var ticket string
		ticket, e = h.o.Tickets.Mint(url, 60*time.Second)
		value = map[string]any{"ticket": ticket, "expires_in_secs": 60}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	if value == nil {
		w.WriteHeader(200)
	} else {
		write(w, r, 200, value)
	}
}
func (h *AssistHandler) session(ctx context.Context, a auth.Context, wid, id string) (sessionmodel.Session, error) {
	s, e := h.o.Sessions.Get(ctx, id)
	if e != nil {
		return s, e
	}
	if s.WorkspaceID != wid {
		return s, core.Error{Kind: core.NotFound, Detail: "session " + id}
	}
	if e := resourceaccess.New(h.o.Reader.Store).Check(ctx, a.EffectiveUser, s); e != nil {
		return s, e
	}
	if !access.SessionOwnerOrAdmin(ctx, access.NewRoleChecker(h.o.Reader.Store), a.EffectiveUser, wid, s.CreatedBy) {
		return s, forbidden("not the session owner or a workspace admin")
	}
	return s, nil
}
func (h *AssistHandler) send(ctx context.Context, a auth.Context, wid, id, sid string, request *http.Request) error {
	mark, ok, e := h.base.marks.Get(ctx, id)
	if e != nil {
		return e
	}
	if !ok || mark.WorkspaceID != wid {
		return core.Error{Kind: core.NotFound, Detail: "browser annotation " + id}
	}
	target, e := h.session(ctx, a, wid, sid)
	if e != nil {
		return e
	}
	title := mark.URL
	if mark.TabID != nil {
		tab, exists, e := h.base.tabs.Get(ctx, *mark.TabID)
		if e != nil {
			return e
		}
		if exists && tab.WorkspaceID == wid && tab.Title != "" {
			title = tab.Title
		}
	}
	return h.sendBrowserContext(ctx, request, a, wid, target, browser.BuildContextBlock(mark, title, core.NewID())+"\n")
}
func parsePromptURL(url string) error { return browser.ValidateAbsoluteURL(url) }

func (h *AssistHandler) pageTitle(ctx context.Context, wid, url string) (string, error) {
	tabs, e := h.base.tabs.List(ctx, wid)
	if e != nil {
		return "", e
	}
	for _, t := range tabs {
		if t.URL == url {
			if t.Title != "" {
				return t.Title, nil
			}
			break
		}
	}
	return url, nil
}
func (h *AssistHandler) ask(ctx context.Context, a auth.Context, wid, sid, url, text string, ids []string, request *http.Request) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return invalid("text is required")
	}
	if utf8.RuneCountInString(text) > browser.AskTextMaxChars {
		return invalid(fmt.Sprintf("text too long (max %d chars)", browser.AskTextMaxChars))
	}
	if len(ids) > browser.AskMaxMarks {
		return invalid(fmt.Sprintf("too many annotation_ids (max %d)", browser.AskMaxMarks))
	}
	if e := parsePromptURL(url); e != nil {
		return e
	}
	target, e := h.session(ctx, a, wid, sid)
	if e != nil {
		return e
	}
	marks := make([]browser.Annotation, 0, len(ids))
	for _, id := range ids {
		mark, exists, e := h.base.marks.Get(ctx, id)
		if e != nil {
			return e
		}
		if !exists || mark.WorkspaceID != wid {
			return core.Error{Kind: core.NotFound, Detail: "browser annotation " + id}
		}
		marks = append(marks, mark)
	}
	title, e := h.pageTitle(ctx, wid, url)
	if e != nil {
		return e
	}
	return h.sendBrowserContext(ctx, request, a, wid, target, browser.BuildAskBlock(url, title, marks, text, core.NewID())+"\n")
}
func capMarkdown(s string) string {
	r := []rune(s)
	if len(r) > browser.SummaryMaxChars {
		return string(r[:browser.SummaryMaxChars])
	}
	return s
}
func (h *AssistHandler) saveVault(ctx context.Context, wid, url string, id int64, summary *string) (any, error) {
	if strings.TrimSpace(url) == "" {
		return nil, invalid("url is required")
	}
	var title, content string
	var e error
	if summary != nil {
		if e = parsePromptURL(url); e != nil {
			return nil, e
		}
		title, e = h.pageTitle(ctx, wid, url)
		content = *summary
	} else {
		if e = h.o.Reader.Guard.CheckURL(ctx, url); e != nil {
			return nil, invalid(e.Error())
		}
		var page browser.Page
		page, e = h.o.Reader.Reader.PageShared(ctx, wid, url, false)
		title, content = page.Title, capMarkdown(page.Markdown)
	}
	if e != nil {
		return nil, engineError(e)
	}
	marks, e := h.base.marks.ListForURL(ctx, wid, url)
	if e != nil {
		return nil, e
	}
	meta, e := h.o.Vault.WriteNote(ctx, wid, id, VaultNotePath(url), BuildVaultNote(url, title, content, marks, time.Now()), nil)
	if e != nil {
		return nil, e
	}
	return map[string]string{"note_path": meta.Path}, nil
}
func (h *AssistHandler) summarize(ctx context.Context, a auth.Context, wid, url string) (any, error) {
	if e := h.o.Reader.Guard.CheckURL(ctx, url); e != nil {
		return nil, invalid(e.Error())
	}
	page, e := h.o.Reader.Reader.PageShared(ctx, wid, url, false)
	if e != nil {
		return nil, engineError(e)
	}
	ws, e := workspaces.New(h.o.Reader.Store).Get(ctx, wid)
	if e != nil {
		return nil, e
	}
	dir := filepath.Join(h.o.DataDir, "browser_summarize", core.NewID())
	if e = os.MkdirAll(dir, 0777); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "browser summarize dir: " + e.Error()}
	}
	defer os.RemoveAll(dir)
	provider := h.o.Providers.ResolveOrFallback(ctx, &ws, nil, "browser_summarize")
	_ = h.o.Trust.Ensure(provider, dir)
	meta, _ := json.Marshal(map[string]string{"source": "browser_summarize", "url": page.URL})
	guard := &summaryKillGuard{sessions: h.o.Sessions}
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(cancelDone); guard.cancel() })
	defer func() {
		if !stop() {
			<-cancelDone
		}
	}()
	turn, e := h.o.Turns.RunSessionTurn(ctx, ws, a.EffectiveUser, agentrun.TurnRequest{Title: "Browser summary: " + page.Title, CWD: dir, Provider: provider, Meta: meta, Prompt: browser.BuildSummarizePrompt(page.URL, page.Title, capMarkdown(page.Markdown), core.NewID()), StuckAfter: agentrun.StuckIdle, OnReady: guard.arm})
	if ctx.Err() != nil {
		guard.cancel()
	}
	guard.disarm()
	if e != nil {
		return nil, e
	}
	return map[string]any{"summary": strings.TrimSpace(turn.Reply), "engine": page.Engine, "degraded": page.Degraded}, nil
}

type summaryKillGuard struct {
	mu                          sync.Mutex
	sessions                    AssistSessions
	sid                         string
	cancelled, disarmed, killed bool
}

func (g *summaryKillGuard) arm(id string) {
	g.mu.Lock()
	g.sid = id
	kill := g.cancelled && !g.disarmed && !g.killed
	if kill {
		g.killed = true
	}
	g.mu.Unlock()
	if kill {
		_ = g.sessions.KillSession(context.Background(), id)
	}
}
func (g *summaryKillGuard) cancel() {
	g.mu.Lock()
	g.cancelled = true
	id := g.sid
	kill := id != "" && !g.disarmed && !g.killed
	if kill {
		g.killed = true
	}
	g.mu.Unlock()
	if kill {
		_ = g.sessions.KillSession(context.Background(), id)
	}
}
func (g *summaryKillGuard) disarm() { g.mu.Lock(); g.disarmed = true; g.mu.Unlock() }

var errLoginThrottled = errors.New("browser login throttled")

func (h *AssistHandler) login(ctx context.Context, wid, rawDomain string) (any, error) {
	domain := browser.NormalizeDomain(rawDomain)
	if domain == "" {
		return nil, invalid("domain is required")
	}
	if !h.o.Throttle.TryAcquire(domain) {
		slog.Warn("browser_login rate-limited", "domain", domain)
		return nil, errLoginThrottled
	}
	creds, e := h.base.creds.List(ctx, wid)
	if e != nil {
		return nil, e
	}
	var chosen *browser.Credential
	matching := false
	for i, c := range creds {
		if c.Domain == domain {
			matching = true
			if c.AllowAgentUse {
				chosen = &creds[i]
				break
			}
		}
	}
	if !matching {
		return nil, core.Error{Kind: core.NotFound, Detail: "no browser credential for domain " + domain}
	}
	if chosen == nil {
		return nil, forbidden("credential not enabled for agents")
	}
	password, exists, e := h.o.Reader.Secrets.Get(chosen.KeychainRef)
	if e != nil {
		return nil, e
	}
	if !exists {
		return nil, core.Error{Kind: core.NotFound, Detail: "secret for browser credential " + chosen.ID}
	}
	url := "https://" + domain + "/"
	if e = h.o.Reader.Guard.CheckURL(ctx, url); e != nil {
		return nil, invalid(e.Error())
	}
	result, e := h.o.Login.Login(ctx, url, chosen.Username, password)
	password = ""
	if e != nil {
		slog.Warn("browser_login engine error", "domain", domain, "error", e)
		return nil, engineError(e)
	}
	_ = h.base.creds.TouchLastUsed(ctx, chosen.ID)
	slog.Info("browser_login attempted", "domain", domain, "logged_in", result.LoggedIn, "engine", result.Engine)
	return result, nil
}
