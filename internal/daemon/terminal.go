package daemon

import (
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/httpjson"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/websocket"
)

// mountTerminal borrows the daemon's actual manager, token repository and state.
// The application must close/join the returned transport before stopping the
// manager or closing its store. Limits are the same object used by HTTP auth.
func mountTerminal(router *gin.Engine, store *state.Store, tokens *auth.Repo, manager *sessionmanager.Manager, options BootOptions) (*websocket.Terminal, error) {
	if router == nil || store == nil || tokens == nil || manager == nil {
		return nil, fmt.Errorf("terminal mount requires router, state, tokens and actual session manager")
	}
	limits := options.AuthLimits
	if limits == nil {
		limits = authhttp.ProcessLimits()
	}
	resources := resourceaccess.New(store)
	policy, e := websocket.NewTerminalPolicy(websocket.TerminalPolicyConfig{Authenticator: tokens, Roles: access.NewRoleChecker(store), Sessions: manager, Throttle: limits, CheckResource: resources.Check})
	if e != nil {
		return nil, e
	}
	transport, e := websocket.NewTerminal(websocket.TerminalConfig{Policy: policy, Manager: manager, ResourceBound: resourceaccess.ResourceBound})
	if e != nil {
		return nil, e
	}
	serve := func(c *gin.Context) {
		// Axum Path extraction precedes the authentication middleware body. Read
		// the escaped segment, not Gin's already-decoded Param, to decode once.
		raw := strings.TrimPrefix(c.Request.URL.EscapedPath(), "/ws/term/")
		id, e := url.PathUnescape(raw)
		if e != nil || !utf8.ValidString(id) {
			httpjson.Text(c.Writer, 400, "Invalid URL: Cannot percent-decode invalid UTF-8")
			return
		}
		transport.ServeSession(c.Writer, c.Request, id)
	}
	router.GET("/ws/term/:id", serve)
	// Axum get routes HEAD through auth first, then the upgrade extractor405.
	router.HEAD("/ws/term/:id", serve)
	return transport, nil
}
