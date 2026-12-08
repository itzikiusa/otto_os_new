package browser

import (
	"context"
	"errors"
	"fmt"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"strings"
	"sync/atomic"
	"time"
)

type CDPOptions struct {
	URL    string
	Guard  *netguard.Guard
	Parser sqlast.HTMLParser
}
type LightpandaEngine struct {
	url         string
	guard       *netguard.Guard
	extractor   *ParserExtractor
	unsupported atomic.Bool
	budget      time.Duration
}

func NewLightpandaEngine(o CDPOptions) (*LightpandaEngine, error) {
	if o.URL == "" || o.Guard == nil {
		return nil, fmt.Errorf("browser: trusted CDP URL and target netguard are required")
	}
	extractor, err := NewParserExtractor(o.Parser)
	if err != nil {
		return nil, err
	}
	return &LightpandaEngine{url: o.URL, guard: o.Guard, extractor: extractor, budget: PageTimeoutSeconds * time.Second}, nil
}
func (e *LightpandaEngine) Name() string      { return "lightpanda" }
func (e *LightpandaEngine) Usable() bool      { return !e.unsupported.Load() }
func (e *LightpandaEngine) OwnsProcess() bool { return false }
func unsupportedInterception() error {
	return &EngineError{Kind: Unavailable, Message: "lightpanda cannot intercept requests (CDP Fetch domain), so its redirects and subresources can't be SSRF-checked"}
}
func mapCDP(err error) error {
	var ce *CDPError
	if !errors.As(err, &ce) {
		return err
	}
	switch ce.Kind {
	case CDPConnect:
		return &EngineError{Kind: Unavailable, Message: ce.Message}
	case CDPClosed:
		return &EngineError{Kind: Unavailable, Message: "cdp websocket closed"}
	case CDPProtocol:
		return &EngineError{Kind: Navigation, Message: ce.Message}
	case CDPTimeout:
		return &EngineError{Kind: Timeout, Seconds: PageTimeoutSeconds}
	default:
		return &EngineError{Kind: Navigation, Message: ce.Error()}
	}
}
func (e *LightpandaEngine) flowError(parent, flow context.Context, err error) error {
	if parent.Err() != nil {
		return context.Cause(parent)
	}
	if flow.Err() != nil {
		return &EngineError{Kind: Timeout, Seconds: PageTimeoutSeconds}
	}
	return mapCDP(err)
}
func (e *LightpandaEngine) FetchPage(parent context.Context, target string) (Page, error) {
	ctx, cancel := context.WithTimeout(parent, e.budget)
	defer cancel()
	html, err := e.snapshot(ctx, target)
	if err != nil {
		return Page{}, e.flowError(parent, ctx, err)
	}
	if len(html) > PageByteCap {
		return Page{}, &EngineError{Kind: TooLarge, Limit: PageByteCap}
	}
	return e.extractor.Extract(parent, target, html, false, e.Name())
}
func (e *LightpandaEngine) snapshot(ctx context.Context, target string) (string, error) {
	c, err := DialCDP(ctx, e.url)
	if err != nil {
		return "", err
	}
	defer c.Close()
	isolation, err := c.stringCall(ctx, "Target.createBrowserContext", map[string]any{}, "", "browserContextId")
	if err != nil {
		var ce *CDPError
		if !errors.As(err, &ce) || ce.Kind != CDPProtocol {
			return "", err
		}
		isolation = ""
	}
	if isolation != "" {
		defer c.call(ctx, "Target.disposeBrowserContext", map[string]any{"browserContextId": isolation}, "")
	}
	session, targetID, err := e.openTarget(ctx, c, isolation)
	if err != nil {
		return "", err
	}
	defer c.call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID}, "")
	if err = e.navigate(ctx, c, session, target); err != nil {
		return "", err
	}
	value, err := c.evaluate(ctx, session, "document.documentElement.outerHTML")
	if err != nil {
		return "", err
	}
	html, ok := value.(string)
	if !ok {
		return "", &CDPError{Kind: CDPProtocol, Message: "Runtime.evaluate: no string value"}
	}
	return html, nil
}

// Target cleanup is tied to its browser context/client lifetime. Explicit
// close executes before context disposal when the operation remains admitted.
func (e *LightpandaEngine) openTarget(ctx context.Context, c *CDPClient, isolation string) (string, string, error) {
	params := map[string]any{"url": "about:blank"}
	if isolation != "" {
		params["browserContextId"] = isolation
	}
	target, err := c.stringCall(ctx, "Target.createTarget", params, "", "targetId")
	if err != nil {
		return "", "", err
	}
	session, err := c.stringCall(ctx, "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, "", "sessionId")
	if err != nil {
		return "", "", err
	}
	if _, err = c.call(ctx, "Page.enable", map[string]any{}, session); err != nil {
		return "", "", err
	}
	return session, target, nil
}
func (e *LightpandaEngine) navigate(ctx context.Context, c *CDPClient, session, target string) error {
	if !e.Usable() {
		return unsupportedInterception()
	}
	if _, err := c.call(ctx, "Fetch.enable", map[string]any{"patterns": []any{map[string]any{"urlPattern": "*", "requestStage": "Request"}}}, session); err != nil {
		var ce *CDPError
		if errors.As(err, &ce) && ce.Kind == CDPProtocol {
			e.unsupported.Store(true)
			return unsupportedInterception()
		}
		return err
	}
	pumpCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	nav, load := make(chan error, 1), make(chan error, 1)
	go func() { _, err := c.call(pumpCtx, "Page.navigate", map[string]any{"url": target}, session); nav <- err }()
	go func() { load <- e.pump(pumpCtx, c, session, PageTimeoutSeconds*time.Second) }()
	var err error
	select {
	case err = <-nav:
		if err != nil {
			cancel()
		}
		other := <-load
		if err == nil {
			err = other
		}
	case err = <-load:
		if err != nil {
			cancel()
		}
		other := <-nav
		if err == nil {
			err = other
		}
	}
	if err != nil {
		return err
	}
	href, err := c.evaluate(ctx, session, "location.href")
	if err != nil {
		return err
	}
	if !e.requestAllowed(ctx, cdpString(href)) {
		return &CDPError{Kind: CDPBlocked, Message: cdpHost(cdpString(href))}
	}
	return nil
}
func (e *LightpandaEngine) pump(parent context.Context, c *CDPClient, session string, budget time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	verdicts := map[string]bool{}
	for {
		event, err := c.nextEvent(ctx)
		if err != nil {
			if parent.Err() == nil && ctx.Err() != nil {
				return &CDPError{Kind: CDPTimeout, Message: "Page.loadEventFired"}
			}
			return err
		}
		switch event.method {
		case "Page.loadEventFired":
			return nil
		case "Fetch.requestPaused":
			requestID, ok := cdpField(event.params, "requestId").(string)
			if !ok {
				continue
			}
			raw := cdpString(cdpField(cdpField(event.params, "request"), "url"))
			key := cdpOrigin(raw)
			allowed, seen := verdicts[key]
			if !seen {
				allowed = e.requestAllowed(ctx, raw)
				verdicts[key] = allowed
			}
			if allowed {
				if _, err = c.call(ctx, "Fetch.continueRequest", map[string]any{"requestId": requestID}, session); err != nil {
					return err
				}
			} else {
				_, _ = c.call(ctx, "Fetch.failRequest", map[string]any{"requestId": requestID, "errorReason": "BlockedByClient"}, session)
				kind, has := cdpField(event.params, "resourceType").(string)
				if !has || kind == "Document" {
					return &CDPError{Kind: CDPBlocked, Message: cdpHost(raw)}
				}
			}
		}
	}
}
func (e *LightpandaEngine) requestAllowed(ctx context.Context, raw string) bool {
	u, err := whatwg.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme() {
	case "data", "blob", "about":
		return true
	}
	return e.guard.CheckURL(ctx, raw) == nil
}
func cdpOrigin(raw string) string {
	u, err := whatwg.Parse(raw)
	if err != nil {
		return raw
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme() {
		case "http", "ws":
			port = "80"
		case "https", "wss":
			port = "443"
		case "ftp":
			port = "21"
		default:
			port = "0"
		}
	}
	return u.Scheme() + "://" + u.Hostname() + ":" + port
}
func cdpHost(raw string) string {
	u, err := whatwg.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "an unparseable url"
	}
	return u.Hostname()
}

type loginOrigin struct {
	host         string
	requireHTTPS bool
}

func newLoginOrigin(raw string) (loginOrigin, bool) {
	u, err := whatwg.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return loginOrigin{}, false
	}
	return loginOrigin{asciiLower(strings.TrimRight(u.Hostname(), ".")), u.Scheme() == "https"}, true
}
func (o loginOrigin) allows(protocol, host string) bool {
	h := asciiLower(strings.TrimRight(host, "."))
	if o.requireHTTPS && protocol != "https:" {
		return false
	}
	return h == o.host || len(h) > len(o.host)+1 && strings.HasSuffix(h, "."+o.host) || o.host == "www."+h
}
func (e *LightpandaEngine) Login(parent context.Context, target, user, password string) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, e.budget)
	defer cancel()
	ok, err := e.login(ctx, target, user, password)
	if err != nil {
		return false, e.flowError(parent, ctx, err)
	}
	return ok, nil
}
func (e *LightpandaEngine) login(ctx context.Context, target, user, password string) (bool, error) {
	c, err := DialCDP(ctx, e.url)
	if err != nil {
		return false, err
	}
	defer c.Close()
	isolation, err := c.stringCall(ctx, "Target.createBrowserContext", map[string]any{}, "", "browserContextId")
	if err != nil {
		return false, &EngineError{Kind: Unavailable, Message: "lightpanda cannot create an isolated browser context for sign-in: " + err.Error()}
	}
	defer c.call(ctx, "Target.disposeBrowserContext", map[string]any{"browserContextId": isolation}, "")
	session, targetID, err := e.openTarget(ctx, c, isolation)
	if err != nil {
		return false, err
	}
	defer c.call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID}, "")
	if err = e.navigate(ctx, c, session, target); err != nil {
		return false, err
	}
	origin, ok := newLoginOrigin(target)
	if !ok {
		return false, &EngineError{Kind: Navigation, Message: "login url has no host"}
	}
	outcome, err := c.evaluate(ctx, session, fillAndSubmitExpression(user, password, origin))
	if err != nil {
		var ce *CDPError
		if errors.As(err, &ce) && ce.Kind == CDPProtocol {
			return false, &EngineError{Kind: Navigation, Message: "the login page's script failed while filling the form"}
		}
		return false, err
	}
	refusal := ""
	switch cdpString(outcome) {
	case "no-password-field":
		refusal = "no password field found on login page"
	case "wrong-origin":
		refusal = "login page is served from a different site than the credential's domain; refusing to fill credentials"
	case "wrong-form-action":
		refusal = "login form would submit to a different site (or over plain http); refusing to fill credentials"
	}
	if refusal != "" {
		return false, &EngineError{Kind: Navigation, Message: refusal}
	}
	if err = e.pump(ctx, c, session, 5*time.Second); err != nil {
		var ce *CDPError
		if errors.As(err, &ce) && ce.Kind == CDPBlocked {
			return false, err
		}
	}
	present, err := c.evaluate(ctx, session, `!!document.querySelector('input[type="password"]')`)
	if err != nil {
		return false, err
	}
	still, ok := present.(bool)
	return ok && !still, nil
}
