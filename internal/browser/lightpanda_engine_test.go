package browser

import (
	"context"
	"errors"
	"github.com/gorilla/websocket"
	"net/http"
	"net/netip"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync"
	"testing"
	"time"
)

type publicCDPResolver struct{}

func (publicCDPResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
}

type cdpScenario struct {
	mu                                    sync.Mutex
	methods                               []string
	requestURL                            string
	noFetch, noContext, scriptError, hang bool
	pendingNav                            any
}

func (s *cdpScenario) respond(c *websocket.Conn, m map[string]any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	method := m["method"].(string)
	s.methods = append(s.methods, method)
	id := m["id"]
	params, _ := m["params"].(map[string]any)
	result := any(map[string]any{})
	reply := func(id, result any) { c.WriteJSON(map[string]any{"id": id, "result": result}) }
	fail := func(msg string) {
		c.WriteJSON(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": msg}})
	}
	switch method {
	case "Target.createBrowserContext":
		if s.noContext {
			fail("context unsupported")
			return true
		}
		result = map[string]any{"browserContextId": "ctx"}
	case "Target.createTarget":
		result = map[string]any{"targetId": "target"}
	case "Target.attachToTarget":
		result = map[string]any{"sessionId": "session"}
	case "Fetch.enable":
		if s.noFetch {
			fail("Fetch unsupported")
			return true
		}
	case "Page.navigate":
		s.pendingNav = id
		if s.hang {
			return true
		}
		target := s.requestURL
		if target == "" {
			target = "https://example.com/"
		}
		c.WriteJSON(map[string]any{"method": "Fetch.requestPaused", "params": map[string]any{"requestId": "request", "request": map[string]any{"url": target}, "resourceType": "Document"}})
		return true
	case "Fetch.continueRequest":
		reply(s.pendingNav, map[string]any{})
		s.pendingNav = nil
		c.WriteJSON(map[string]any{"method": "Page.loadEventFired", "params": map[string]any{}})
	case "Fetch.failRequest":
		if s.pendingNav != nil {
			reply(s.pendingNav, map[string]any{})
			s.pendingNav = nil
		}
	case "Runtime.evaluate":
		expression, _ := params["expression"].(string)
		value := any(nil)
		switch expression {
		case "location.href":
			value = "https://example.com/"
		case "document.documentElement.outerHTML":
			value = "<p>JS</p>"
		case `!!document.querySelector('input[type="password"]')`:
			value = false
		default:
			if s.scriptError {
				result = map[string]any{"exceptionDetails": map[string]any{"exception": "secret-sentinel"}}
				reply(id, result)
				return true
			}
			value = "submitted"
			c.WriteJSON(map[string]any{"method": "Page.loadEventFired", "params": map[string]any{}})
		}
		result = map[string]any{"result": map[string]any{"value": value}}
	}
	reply(id, result)
	return true
}
func engineFixture(t *testing.T, s *cdpScenario) *LightpandaEngine {
	t.Helper()
	guard := &netguard.Guard{Resolver: publicCDPResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
	e, err := NewLightpandaEngine(CDPOptions{URL: cdpPeer(t, s.respond), Guard: guard, Parser: new(queryParser)})
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func TestLightpandaGuardPumpConcurrentNavigationAndCleanup(t *testing.T) {
	s := new(cdpScenario)
	e := engineFixture(t, s)
	page, err := e.FetchPage(context.Background(), "https://example.com/")
	if err != nil || page.HTML != "<p>JS</p>" || page.Degraded || page.Engine != "lightpanda" {
		t.Fatal(page, err)
	}
	s.mu.Lock()
	methods := strings.Join(s.methods, ",")
	s.mu.Unlock()
	for _, name := range []string{"Fetch.enable", "Fetch.continueRequest", "Target.closeTarget", "Target.disposeBrowserContext"} {
		if !strings.Contains(methods, name) {
			t.Fatal("missing guarded cleanup path", name, methods)
		}
	}
}
func TestLightpandaBlockedDocumentAndUnsupportedInterception(t *testing.T) {
	s := &cdpScenario{requestURL: "http://169.254.169.254/secret?token=hide"}
	e := engineFixture(t, s)
	_, err := e.FetchPage(context.Background(), "https://example.com/")
	var ee *EngineError
	if !errors.As(err, &ee) || ee.Kind != Navigation || !strings.Contains(err.Error(), "169.254.169.254") || strings.Contains(err.Error(), "hide") {
		t.Fatal(err)
	}
	s = &cdpScenario{noFetch: true}
	e = engineFixture(t, s)
	_, err = e.FetchPage(context.Background(), "https://example.com/")
	if !errors.As(err, &ee) || ee.Kind != Unavailable || e.Usable() {
		t.Fatal(err, e.Usable())
	}
}
func TestLightpandaLoginRequiresIsolationAndSanitizesScriptFailure(t *testing.T) {
	s := &cdpScenario{noContext: true}
	e := engineFixture(t, s)
	_, err := e.Login(context.Background(), "https://example.com/", "u", "secret-sentinel")
	var ee *EngineError
	if !errors.As(err, &ee) || ee.Kind != Unavailable {
		t.Fatal(err)
	}
	s.mu.Lock()
	methods := strings.Join(s.methods, ",")
	s.mu.Unlock()
	if strings.Contains(methods, "Runtime.evaluate") {
		t.Fatal("typed credentials without isolation", methods)
	}
	s = &cdpScenario{scriptError: true}
	e = engineFixture(t, s)
	_, err = e.Login(context.Background(), "https://example.com/", "u", "secret-sentinel")
	if err == nil || strings.Contains(err.Error(), "secret-sentinel") || !strings.Contains(err.Error(), "login page's script failed") {
		t.Fatal(err)
	}
}
func TestLightpandaAbsoluteBudgetAndLoginOriginScript(t *testing.T) {
	e := engineFixture(t, &cdpScenario{hang: true})
	e.budget = 30 * time.Millisecond
	_, err := e.FetchPage(context.Background(), "https://example.com/")
	var ee *EngineError
	if !errors.As(err, &ee) || ee.Kind != Timeout {
		t.Fatal(err)
	}
	origin, ok := newLoginOrigin("https://Example.com./")
	if !ok || origin.host != "example.com" || !origin.allows("https:", "login.example.com") || origin.allows("http:", "example.com") || origin.allows("https:", "example.com.evil.com") {
		t.Fatal(origin)
	}
	js := fillAndSubmitExpression("u", `p"w`, origin)
	if strings.Index(js, "'wrong-origin'") > strings.Index(js, "pwd.value") || !strings.Contains(js, `var EXP = "example.com"`) || !strings.Contains(js, `"p\"w"`) {
		t.Fatal(js)
	}
}

func TestLightpandaReadDefaultContextFallbackAndLoginSuccess(t *testing.T) {
	e := engineFixture(t, &cdpScenario{noContext: true})
	if _, err := e.FetchPage(context.Background(), "https://example.com/"); err != nil {
		t.Fatal("source read must permit context-protocol fallback", err)
	}
	e = engineFixture(t, new(cdpScenario))
	ok, err := e.Login(context.Background(), "https://example.com/", "user", "private-password")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
}
