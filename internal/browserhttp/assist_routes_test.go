package browserhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/agentrun"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/vault"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
)

type assistSessions struct {
	session sessionmodel.Session
	input   string
	kill    int
}

func (s *assistSessions) Get(context.Context, string) (sessionmodel.Session, error) {
	return s.session, nil
}
func (s *assistSessions) HumanInput(_ context.Context, id, user string, scoped, initiated bool, b []byte) error {
	if scoped || !initiated {
		panic("input policy")
	}
	s.input = string(b)
	return nil
}
func (s *assistSessions) KillSession(context.Context, string) error { s.kill++; return nil }

type assistTurns struct{ request agentrun.TurnRequest }

func (s *assistTurns) RunSessionTurn(_ context.Context, _ workspaces.Workspace, _ identity.User, r agentrun.TurnRequest) (agentrun.TurnResult, error) {
	s.request = r
	r.OnReady("summary-session")
	return agentrun.TurnResult{Reply: " summary ", SessionID: "summary-session"}, nil
}

type assistProvider struct{}

func (assistProvider) ResolveOrFallback(context.Context, *workspaces.Workspace, *string, string) string {
	return "fixture"
}

type assistTrust struct{}

func (assistTrust) Ensure(string, string) error { return nil }

type assistVault struct{ content string }

func (v *assistVault) WriteNote(_ context.Context, _ string, _ int64, path, content string, _ *string) (vault.NoteMeta, error) {
	v.content = content
	return vault.NoteMeta{Path: path}, nil
}

type assistReader struct{ calls int }

func (r *assistReader) PageShared(_ context.Context, _ string, url string, _ bool) (browser.Page, error) {
	r.calls++
	return browser.Page{URL: url, Title: "Page", Markdown: "Body", Engine: "fixture"}, nil
}
func (*assistReader) QueryShared(context.Context, string, string, string, bool) ([]browser.MatchedNode, error) {
	return nil, nil
}
func (*assistReader) Login(context.Context, string, string, string) (browser.LoginResult, error) {
	return browser.LoginResult{LoggedIn: true, Engine: "fixture"}, nil
}
func assistSetup(t *testing.T) (*AssistHandler, *assistSessions, *assistTurns, *assistVault, *assistReader, string) {
	t.Helper()
	store, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	_, e = store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('root','root','fixture','Root',1,'2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store).Create(context.Background(), "fixture", t.TempDir(), "root")
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(64)
	t.Cleanup(func() { bus.Close() })
	reader := &assistReader{}
	sessions := &assistSessions{session: sessionmodel.Session{ID: "session", WorkspaceID: ws.ID, CreatedBy: "root"}}
	turns := &assistTurns{}
	v := &assistVault{}
	h, e := NewAssistRoutes(AssistOptions{Reader: Options{Store: store, Secrets: &testSecrets{m: map[string]string{}}, Events: bus, Resolve: func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}, nil
	}, Policy: &testPolicy{store: store}, Reader: reader, Parser: testParser{}, Guard: &netguard.Guard{Resolver: privateResolver{}}}, Sessions: sessions, Turns: turns, Providers: assistProvider{}, Trust: assistTrust{}, Vault: v, Login: reader, DataDir: t.TempDir(), Throttle: NewLoginThrottle(nil), Tickets: NewProxyTickets(nil)})
	if e != nil {
		t.Fatal(e)
	}
	return h, sessions, turns, v, reader, ws.ID
}
func TestBrowserAssistAskAndSendWorkspacePolicy(t *testing.T) {
	h, s, _, _, _, wid := assistSetup(t)
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/ask", `{"session_id":"session","url":"https://example.com","text":" Question "}`)
	if w.Code != 200 || !strings.HasSuffix(s.input, "Question\n") {
		t.Fatal(w.Code, w.Body.String(), s.input)
	}
	s.session.WorkspaceID = "other"
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/ask", `{"session_id":"session","url":"https://example.com","text":"Question"}`)
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	s.session.WorkspaceID = wid
	for _, body := range []string{`{"session_id":"session","url":"https://example.com","text":" "}`, `{"session_id":"session","url":"broken","text":"Question"}`} {
		if w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/ask", body); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestBrowserAssistSummaryAndVaultFlow(t *testing.T) {
	h, _, turns, v, reader, wid := assistSetup(t)
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/summarize", `{"url":"https://example.com"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"summary":"summary"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if turns.request.ExistingSessionID != nil || turns.request.Provider != "fixture" || !strings.Contains(string(turns.request.Meta), "browser_summarize") {
		t.Fatal(turns.request)
	}
	if _, e := os.Stat(turns.request.CWD); !os.IsNotExist(e) {
		t.Fatal("summary directory remains", e)
	}
	before := reader.calls
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/vault-save", `{"url":"https://example.com","vault_id":1,"summary":"User summary"}`)
	if w.Code != 200 || reader.calls != before || !strings.Contains(v.content, "User summary") {
		t.Fatal(w.Code, w.Body.String(), v.content)
	}
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/vault-save", `{"url":"broken","vault_id":1,"summary":"summary"}`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestBrowserAssistLoginAndProxyTicketFlow(t *testing.T) {
	h, _, _, _, _, wid := assistSetup(t)
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/login", `{"domain":"example.com"}`)
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	for i := 0; i < 2; i++ {
		preLimit := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/login", `{"domain":"example.com"}`)
		if preLimit.Code != 404 {
			t.Fatal(preLimit.Code, preLimit.Body.String())
		}
	}
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/login", `{"domain":"example.com"}`)
	if w.Code != 429 || w.Header().Get("Retry-After") != "60" {
		t.Fatal(w.Code, w.Header())
	}
	w = call(h, "POST", "/api/v1/browser/proxy-ticket", `{"url":" https://example.com "}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var body struct {
		Ticket  string `json:"ticket"`
		Expires int    `json:"expires_in_secs"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil || body.Expires != 60 || !h.o.Tickets.Redeem(body.Ticket, "https://example.com") {
		t.Fatal(body, e)
	}
	w = call(h, "POST", "/api/v1/browser/proxy-ticket", `{"url":"file:///tmp/a"}`)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestBrowserAssistResourceBoundSessionsDeniedBeforeInput(t *testing.T) {
	h, s, _, _, _, wid := assistSetup(t)
	s.session.Meta = json.RawMessage(`{"k8s":{}}`)
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/ask", `{"session_id":"session","url":"https://example.com","text":"MUST_NOT_REACH_PTY"}`)
	if w.Code != 403 || s.input != "" {
		t.Fatal(w.Code, w.Body.String(), s.input)
	}
}

func TestBrowserAssistMarksSendAndSelectedAskPreserveContext(t *testing.T) {
	h, s, _, v, _, wid := assistSetup(t)
	ctx := context.Background()
	tab, e := h.base.tabs.Create(ctx, browser.NewTab{WorkspaceID: wid, URL: "https://example.com"})
	if e != nil {
		t.Fatal(e)
	}
	if e = h.base.tabs.UpdateNav(ctx, tab.ID, tab.URL, "Page title"); e != nil {
		t.Fatal(e)
	}
	mark, e := h.base.marks.Create(ctx, browser.NewAnnotation{WorkspaceID: wid, TabID: &tab.ID, URL: tab.URL, Selector: "#x", Excerpt: "<b>one</b>", Comment: "first note", Color: "yellow"})
	if e != nil {
		t.Fatal(e)
	}
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/annotations/"+mark.ID+"/send", `{"session_id":"session"}`)
	if w.Code != 200 || !strings.Contains(s.input, `[Browser mark] https://example.com — "Page title"`) || !strings.HasSuffix(s.input, "\n") {
		t.Fatal(w.Code, w.Body.String(), s.input)
	}
	body, _ := json.Marshal(map[string]any{"session_id": "session", "url": tab.URL, "text": "Selector: user question", "annotation_ids": []string{mark.ID}})
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/ask", string(body))
	if w.Code != 200 || !strings.Contains(s.input, "[Browser mark 1/1]") || !strings.HasSuffix(s.input, "Question from user:\nSelector: user question\n") {
		t.Fatal(w.Code, w.Body.String(), s.input)
	}
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/vault-save", `{"url":"https://example.com","vault_id":1,"summary":"summary"}`)
	if w.Code != 200 || !strings.Contains(v.content, "## Mark 1") || !strings.Contains(v.content, "first note") {
		t.Fatal(w.Code, v.content)
	}
	s.session.WorkspaceID = "other"
	s.input = ""
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/annotations/"+mark.ID+"/send", `{"session_id":"session"}`)
	if w.Code != 404 || s.input != "" {
		t.Fatal(w.Code, s.input)
	}
}
func TestBrowserAssistLoginCredentialOptInSecretAndUsedAt(t *testing.T) {
	h, _, _, _, _, wid := assistSetup(t)
	ctx := context.Background()
	credential, e := h.base.credentials.Create(ctx, wid, browser.CreateCredentialRequest{Domain: "disabled.example", Username: "user", Password: "TOP_SECRET"})
	if e != nil {
		t.Fatal(e)
	}
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/login", `{"domain":"disabled.example"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "not enabled for agents") {
		t.Fatal(w.Code, w.Body.String())
	}
	enabled := true
	_, e = h.base.credentials.Update(ctx, credential.ID, browser.PatchCredentialRequest{AllowAgentUse: &enabled})
	if e != nil {
		t.Fatal(e)
	}
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/login", `{"domain":"DISABLED.EXAMPLE.."}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "TOP_SECRET") || !strings.Contains(w.Body.String(), `"logged_in":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	row, _, e := h.base.creds.Get(ctx, credential.ID)
	if e != nil || row.LastUsedAt == nil {
		t.Fatal(row, e)
	}
}

type cancellingSummaryTurns struct{ cancel context.CancelFunc }

func (s cancellingSummaryTurns) RunSessionTurn(_ context.Context, _ workspaces.Workspace, _ identity.User, r agentrun.TurnRequest) (agentrun.TurnResult, error) {
	r.OnReady("summary-session")
	s.cancel()
	return agentrun.TurnResult{}, context.Canceled
}
func TestBrowserAssistSummaryCancellationKillsOwnedSession(t *testing.T) {
	h, s, _, _, _, wid := assistSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.o.Turns = cancellingSummaryTurns{cancel: cancel}
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/workspaces/"+wid+"/browser/summarize", strings.NewReader(`{"url":"https://example.com"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if s.kill != 1 {
		t.Fatal("cancelled summary did not kill its owned session", s.kill)
	}
}

func TestBrowserAssistVaultActualDiskAndRole(t *testing.T) {
	h, _, _, _, _, wid := assistSetup(t)
	ctx := context.Background()
	home := t.TempDir()
	engine, e := vault.New(ctx, h.o.Reader.Store, vault.Options{Home: &home, DisableWatch: true})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close() })
	root := t.TempDir()
	record, e := engine.Register(ctx, wid, "browser", &root, true)
	if e != nil {
		t.Fatal(e)
	}
	h.o.Vault = engine
	_, e = h.base.marks.Create(ctx, browser.NewAnnotation{WorkspaceID: wid, URL: "https://a.io/page", Selector: "#x", Excerpt: "<b>x</b>", Text: "x", Comment: "worth remembering", Color: "yellow"})
	if e != nil {
		t.Fatal(e)
	}
	body, _ := json.Marshal(map[string]any{"url": "https://a.io/page", "vault_id": record.ID, "summary": "a hand-provided summary"})
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/vault-save", string(body))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"note_path":"browser/a-io-page.md"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	onDisk, e := os.ReadFile(filepath.Join(root, "browser/a-io-page.md"))
	if e != nil {
		t.Fatal(e)
	}
	for _, part := range []string{`url: "https://a.io/page"`, "tags: [browser]", "## Summary", "a hand-provided summary", "## Mark 1", "worth remembering"} {
		if !strings.Contains(string(onDisk), part) {
			t.Fatal(part, string(onDisk))
		}
	}
	policy := h.base.o.Policy.(*testPolicy)
	policy.denied = true
	w = call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/vault-save", string(body))
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestBrowserAssistAdmissionAndExtraction(t *testing.T) {
	h, _, _, _, _, wid := assistSetup(t)
	root := identity.User{ID: "root", IsRoot: true}
	paths := []string{"/api/v1/workspaces/" + wid + "/browser/ask", "/api/v1/workspaces/" + wid + "/browser/annotations/missing/send", "/api/v1/workspaces/" + wid + "/browser/summarize", "/api/v1/workspaces/" + wid + "/browser/vault-save", "/api/v1/workspaces/" + wid + "/browser/login", "/api/v1/browser/proxy-ticket"}
	for _, actor := range []auth.Context{{EffectiveUser: root, Scope: &auth.SessionScope{}}, {EffectiveUser: root, MCPOnly: true}, {}} {
		h.base.o.Resolve = func(*http.Request) (auth.Context, error) { return actor, nil }
		for _, path := range paths {
			w := call(h, "POST", path, `{`)
			if w.Code != 403 && w.Code != 401 {
				t.Fatal(path, w.Code, w.Body.String())
			}
		}
	}
	h.base.o.Resolve = func(*http.Request) (auth.Context, error) { return auth.Context{EffectiveUser: root}, nil }
	for _, path := range paths {
		w := call(h, "GET", path, "")
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Fatal(path, w.Code, w.Header())
		}
	}
	for _, body := range []string{`{"session_id":"session","url":"https://a.io","text":"Q","annotation_ids":null}`, `{"session_id":"session","url":"https://a.io","text":"Q","text":"duplicate"}`} {
		w := call(h, "POST", paths[0], body)
		if w.Code != 422 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestBrowserAssistLoginSourceAuditDomainWithoutCredentials(t *testing.T) {
	h, _, _, _, _, wid := assistSetup(t)
	ctx := context.Background()
	_, e := h.base.credentials.Create(ctx, wid, browser.CreateCredentialRequest{Domain: "1.1.1.1", Username: "alice", Password: "hunter2", AllowAgentUse: true})
	if e != nil {
		t.Fatal(e)
	}
	var capture bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&capture, nil)))
	defer slog.SetDefault(old)
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/login", `{"domain":"1.1.1.1"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var response browser.LoginResult
	if e := json.Unmarshal(w.Body.Bytes(), &response); e != nil || !response.LoggedIn || response.Engine != "fixture" {
		t.Fatal(response, e)
	}
	for _, secret := range []string{"alice", "hunter2"} {
		if strings.Contains(w.Body.String(), secret) || strings.Contains(capture.String(), secret) {
			t.Fatal("credential leaked")
		}
	}
	if !strings.Contains(capture.String(), "1.1.1.1") {
		t.Fatal("audit missing domain", capture.String())
	}
}

func TestBrowserAssistVaultWorkspaceViewerCannotWrite(t *testing.T) {
	h, _, _, _, _, wid := assistSetup(t)
	store := h.o.Reader.Store
	_, e := store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('viewer','viewer','fixture','Viewer',0,'2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(store).SetMember(context.Background(), wid, "viewer", workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('viewer','browser','edit')`)
	if e != nil {
		t.Fatal(e)
	}
	h.base.o.Resolve = func(*http.Request) (auth.Context, error) {
		return auth.Context{EffectiveUser: identity.User{ID: "viewer"}}, nil
	}
	w := call(h, "POST", "/api/v1/workspaces/"+wid+"/browser/vault-save", `{"url":"https://a.io/page","vault_id":1}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "editor role") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestBrowserAssistSourceURLParseErrorProjection(t *testing.T) {
	for _, tc := range []struct{ url, want string }{{"not a url", "invalid url: relative URL without a base"}, {"https://", "invalid url: empty host"}, {"https://example.com:bad", "invalid url: invalid port number"}, {"https://[bad", "invalid url: invalid IPv6 address"}} {
		e := parsePromptURL(tc.url)
		var typed core.Error
		if !errors.As(e, &typed) || typed.Detail != tc.want {
			t.Fatal(tc.url, e)
		}
	}
	for _, url := range []string{"data:text/plain,hello", "file:///tmp/example", "https://example.com/%not-an-escape"} {
		if e := parsePromptURL(url); e != nil {
			t.Fatal(url, e)
		}
	}
}
