// Package clickhousetransferhttp is the additive ClickHouse raw-transfer HTTP
// adapter. The original database import/export routes remain separate.
package clickhousetransferhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	transfer "otto/internal/clickhousetransfer"
	"otto/internal/core"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/state"
)

type Options struct {
	Service  *transfer.Service
	Database *dbviewer.Service
	Store    *state.Store
	Resolve  func(*http.Request) (auth.Context, error)
	// Authorize is the actual host route/managed-session policy. It is required
	// and is run again with the original credential for every async live check.
	Authorize func(*http.Request, auth.Context) error
	Home      string
}
type handler struct{ o Options }

func New(o Options) (http.Handler, error) {
	if o.Service == nil || o.Database == nil || o.Store == nil || o.Store.Reader == nil || o.Resolve == nil || o.Authorize == nil {
		return nil, errors.New("transfer HTTP requires real transfer/database/state services, authenticated resolver and central policy")
	}
	return &handler{o}, nil
}
func writeJSON(w http.ResponseWriter, r *http.Request, status int, value any) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(value); e != nil {
		http.Error(w, "JSON serialization failed", 500)
		return
	}
	raw := bytes.TrimSuffix(out.Bytes(), []byte{'\n'})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(status)
	if r.Method != "HEAD" {
		_, _ = w.Write(raw)
	}
}
func problem(w http.ResponseWriter, r *http.Request, e error) {
	status, value := core.AsProblem(e)
	writeJSON(w, r, status, value)
}
func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }

type route struct{ connection, job, action, methods string }

func match(path string) (route, bool) {
	rest, ok := strings.CutPrefix(path, "/api/v1/")
	if !ok {
		return route{}, false
	}
	parts := strings.Split(rest, "/")
	var out route
	if len(parts) == 5 && parts[0] == "connections" && parts[2] == "db" && parts[3] == "transfers" {
		out.connection, _ = url.PathUnescape(parts[1])
		out.action = parts[4]
		if out.connection == "" {
			return route{}, false
		}
		switch out.action {
		case "formats", "capabilities":
			out.methods = "GET,HEAD"
		case "import", "export", "upload":
			out.methods = "POST"
		default:
			return route{}, false
		}
		return out, true
	}
	if (len(parts) == 3 || len(parts) == 4) && parts[0] == "db" && parts[1] == "transfers" {
		out.job, _ = url.PathUnescape(parts[2])
		if out.job == "" {
			return route{}, false
		}
		if len(parts) == 3 {
			out.action = "job"
			out.methods = "GET,HEAD"
			return out, true
		}
		if parts[3] == "cancel" {
			out.action = "cancel"
			out.methods = "POST"
			return out, true
		}
	}
	return route{}, false
}
func (h *handler) actor(r *http.Request) (auth.Context, error) {
	a, e := h.o.Resolve(r)
	if e != nil {
		return a, e
	}
	if a.EffectiveUser.ID == "" {
		return a, core.Error{Kind: core.Unauthorized}
	}
	if a.MCPOnly {
		return a, core.Error{Kind: core.Forbidden, Detail: "mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"}
	}
	if a.Scope != nil {
		detail := "share token is scoped to a single session"
		if a.Scope.OTPPending {
			detail = "share requires email-OTP verification"
		}
		return a, core.Error{Kind: core.Forbidden, Detail: detail}
	}
	current, e := identity.New(h.o.Store).Get(r.Context(), a.EffectiveUser.ID)
	if e != nil {
		return a, e
	}
	if current.Disabled {
		return a, core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	a.EffectiveUser = current
	if e = h.o.Authorize(r, a); e != nil {
		return a, e
	}
	if e = access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), current, access.Database, access.View, "Database feature access required"); e != nil {
		return a, e
	}
	return a, nil
}
func (h *handler) live(r *http.Request, user string) transfer.LiveAuthorization {
	captured := r.Clone(context.WithoutCancel(r.Context()))
	captured.Body = http.NoBody
	captured.Header = r.Header.Clone()
	return func(ctx context.Context) error {
		check := captured.Clone(auth.CarryRequestCredential(captured.Context(), ctx))
		a, e := h.actor(check)
		if e != nil {
			return e
		}
		if a.EffectiveUser.ID != user {
			return core.Error{Kind: core.Forbidden, Detail: "credential actor changed"}
		}
		return nil
	}
}
func (h *handler) connection(r *http.Request, id string, user identity.User, write bool) error {
	c, e := h.o.Database.GetConnection(r.Context(), id)
	if e != nil {
		return e
	}
	enforced, e := h.o.Database.IsEnforced(r.Context(), id)
	if e != nil {
		return e
	}
	role := auth.Viewer
	if write && !enforced {
		role = auth.Editor
	}
	if c.WorkspaceID != nil {
		return access.NewRoleChecker(h.o.Store).Check(r.Context(), user, *c.WorkspaceID, role)
	}
	return access.NewGrantsRepo(h.o.Store).CheckGlobal(r.Context(), user, access.Database, access.CapabilityForRole(role), "Database feature access required")
}
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := match(r.URL.EscapedPath())
	if !ok {
		problem(w, r, core.Error{Kind: core.NotFound, Detail: "transfer route"})
		return
	}
	if !strings.Contains(","+rt.methods+",", ","+r.Method+",") {
		w.Header().Set("Allow", rt.methods)
		w.WriteHeader(405)
		return
	}
	actor, e := h.actor(r)
	if e != nil {
		problem(w, r, e)
		return
	}
	tracked := &trackedResponse{ResponseWriter: w}
	e = h.o.Service.RunAuthorized(r.Context(), h.live(r, actor.EffectiveUser.ID), func(ctx context.Context) error {
		stop := context.AfterFunc(ctx, func() { _ = http.NewResponseController(tracked).SetReadDeadline(time.Now()) })
		defer stop()
		h.dispatch(tracked, r.WithContext(ctx), rt, actor)
		return tracked.deferredError
	})
	if e != nil {
		if tracked.started {
			panic(http.ErrAbortHandler)
		}
		clearArtifactHeaders(w.Header())
		problem(w, r, e)
	}
}

type trackedResponse struct {
	http.ResponseWriter
	started bool
	// Only download failures before any bytes are deferred to the enclosing
	// original-credential lease, so one authoritative clean JSON error is sent.
	deferredError error
}

func (w *trackedResponse) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}
func (w *trackedResponse) Write(p []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(p)
}
func (w *trackedResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (h *handler) dispatch(w http.ResponseWriter, r *http.Request, rt route, actor auth.Context) {
	var e error
	if rt.job != "" {
		var job transfer.Job
		if rt.action == "cancel" {
			job, e = h.o.Service.CancelJob(r.Context(), actor.EffectiveUser.ID, rt.job)
		} else {
			job, e = h.o.Service.GetJob(r.Context(), actor.EffectiveUser.ID, rt.job)
		}
		if e != nil {
			problem(w, r, e)
		} else {
			writeJSON(w, r, 200, job)
		}
		return
	}
	if e = h.connection(r, rt.connection, actor.EffectiveUser, rt.action == "import" || rt.action == "export" || rt.action == "upload"); e != nil {
		problem(w, r, e)
		return
	}
	switch rt.action {
	case "formats":
		formats, e := h.o.Service.Formats(r.Context(), rt.connection, actor.EffectiveUser.ID, nodeQuery(r))
		if e != nil {
			problem(w, r, e)
			return
		}
		out := make([]Format, 0, len(formats))
		for _, f := range formats {
			out = append(out, Format{Name: f.Name, Input: f.Input, Output: f.Output})
		}
		writeJSON(w, r, 200, out)
	case "capabilities":
		c, e := h.o.Service.Capabilities(r.Context(), rt.connection, actor.EffectiveUser.ID, nodeQuery(r))
		if e != nil {
			problem(w, r, e)
			return
		}
		writeJSON(w, r, 200, capabilitiesDTO(c))
	case "import", "export":
		h.transfer(w, r, rt, actor)
	case "upload":
		h.upload(w, r, rt, actor)
	}
}
func nodeQuery(r *http.Request) *string {
	database, ok := r.URL.Query()["database"]
	if !ok || len(database) == 0 {
		return nil
	}
	node := "db:" + database[0]
	return &node
}
