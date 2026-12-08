package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/meta"
	"otto/internal/sourceform"
	"otto/internal/state"
	"otto/internal/textutil"
)

var clientErrorSchema = httpjson.Schema{Name: "ClientErrorReq", Fields: []httpjson.Field{{Name: "kind", Kind: httpjson.String, Required: true}, {Name: "message", Kind: httpjson.String, Required: true}, {Name: "stack", Kind: httpjson.String, Default: true}, {Name: "route", Kind: httpjson.String, Default: true}, {Name: "action", Kind: httpjson.String, Default: true}}}

func diagnosticRoute(path string) bool {
	return path == "/api/v1/logs/daemon" || path == "/api/v1/client/errors" || path == "/api/v1/walkthroughs/resolve"
}
func diagnosticQuery(r *http.Request, known ...string) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range sourceform.Pairs(r.URL.RawQuery) {
		accepted := false
		for _, k := range known {
			if p.Key == k {
				accepted = true
				break
			}
		}
		if !accepted {
			continue
		}
		if _, ok := out[p.Key]; ok {
			return nil, fmt.Errorf("Failed to deserialize query string: duplicate field `%s`", p.Key)
		}
		out[p.Key] = p.Value
	}
	return out, nil
}
func diagnosticUint(q map[string]string, key string) (*uint64, error) {
	raw, ok := q[key]
	if !ok {
		return nil, nil
	}
	s := raw
	if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	value, e := strconv.ParseUint(s, 10, 64)
	if e == nil {
		return &value, nil
	}
	reason := "invalid digit found in string"
	if raw == "" {
		reason = "cannot parse integer from empty string"
	} else if errors.Is(e, strconv.ErrRange) {
		reason = "number too large to fit in target type"
	}
	return nil, fmt.Errorf("Failed to deserialize query string: %s: %s", key, reason)
}

// These synchronous leaf operations inherit the global original-IO lifecycle.
// Config's already resolved logDir is captured at composition; no user path is
// accepted and no ambient real-home lookup is performed in a request.
func mountDiagnostics(router *gin.Engine, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, logDir, home string, logger *slog.Logger) gin.HandlerFunc {
	if logDir == "" {
		logDir = filepath.Join(home, "Library", "Logs", "Otto")
	}
	if logger == nil {
		logger = slog.Default()
	}
	resolve := awsFullAuthContext(tokens)
	handler := func(c *gin.Context) {
		r := c.Request
		path := r.URL.EscapedPath()
		logs := path == "/api/v1/logs/daemon"
		report := path == "/api/v1/client/errors"
		a, e := resolve(r)
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if a.MCPOnly {
			WriteProblem(c.Writer, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
			return
		}
		human := caller.IsHuman(a)
		write := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
		r = r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && write}))
		if e = policy.managedWrite(r, a); e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		if a.Scope != nil {
			detail := "share token is scoped to a single session"
			if a.Scope.OTPPending {
				detail = "share requires email-OTP verification"
			}
			WriteProblem(c.Writer, forbidden(detail))
			return
		}
		if logs {
			if e = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Settings, access.Admin, "requires settings:admin"); e != nil {
				WriteProblem(c.Writer, e)
				return
			}
		}
		allowed := r.Method == "GET" || r.Method == "HEAD"
		allow := "GET,HEAD"
		if report {
			allowed = r.Method == "POST"
			allow = "POST"
		}
		if !allowed {
			c.Header("Allow", allow)
			c.Status(405)
			c.Writer.WriteHeaderNow()
			return
		}
		if report {
			body, ok := httpjson.Decode(c.Writer, r, clientErrorSchema)
			if !ok {
				return
			}
			field := func(key string) string { var s string; _ = json.Unmarshal(body[key], &s); return s }
			logger.ErrorContext(r.Context(), "UI fatal error: "+textutil.ClipChars(field("message"), 2000), "target", "otto_client", "user", a.EffectiveUser.Username, "kind", textutil.ClipChars(field("kind"), 64), "route", textutil.ClipChars(field("route"), 256), "action", textutil.ClipChars(field("action"), 32), "stack", textutil.ClipChars(field("stack"), 4000))
			c.Status(204)
			c.Writer.WriteHeaderNow()
			return
		}
		if logs {
			q, e := diagnosticQuery(r, "file", "mode", "lines", "offset")
			if e != nil {
				httpjson.Text(c.Writer, 400, e.Error())
				return
			}
			lines, e := diagnosticUint(q, "lines")
			if e != nil {
				httpjson.Text(c.Writer, 400, e.Error())
				return
			}
			offset, e := diagnosticUint(q, "offset")
			if e != nil {
				httpjson.Text(c.Writer, 400, e.Error())
				return
			}
			if !auth.RootAuthority(r.Context(), a.EffectiveUser) {
				WriteProblem(c.Writer, auth.RootRefusal(r.Context()))
				return
			}
			data, e := meta.ReadDaemonLogs(r.Context(), logDir, meta.DaemonLogsParams{File: q["file"], Mode: q["mode"], Lines: lines, Offset: offset})
			if e != nil {
				WriteProblem(c.Writer, e)
				return
			}
			writeJSON(c.Writer, r, 200, data)
			return
		}
		q, e := diagnosticQuery(r, "url")
		if e != nil {
			httpjson.Text(c.Writer, 400, e.Error())
			return
		}
		raw, exists := q["url"]
		if !exists {
			httpjson.Text(c.Writer, 400, "Failed to deserialize query string: missing field `url`")
			return
		}
		url, e := meta.ResolveWalkthrough(r.Context(), raw)
		if e != nil {
			WriteProblem(c.Writer, e)
			return
		}
		writeJSON(c.Writer, r, 200, struct {
			URL string `json:"url"`
		}{url})
	}
	for _, path := range []string{"/api/v1/logs/daemon", "/api/v1/walkthroughs/resolve"} {
		router.GET(path, handler)
		router.HEAD(path, handler)
	}
	router.POST("/api/v1/client/errors", handler)
	return handler
}
