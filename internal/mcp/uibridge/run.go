package uibridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/uicommands"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/rustutf8"
	"otto/internal/sessionmodel"
	"strings"
	"time"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// HeadlessHTTPFactory creates a fresh, owned source-default HTTP client for
// each UI self-call. The host supplies proxy/TLS and source pooling policy;
// timeout is the command's complete request budget, not a global client cap.
type HeadlessHTTPFactory func(time.Duration) (*http.Client, func(), error)
type RunOptions struct {
	Bridge            *Bridge
	Sessions          agentrefs.SessionReader
	Refs              *agentrefs.Service
	Auth              *auth.Repo
	Events            *events.Bus
	BaseURL           string
	NewHeadlessClient HeadlessHTTPFactory
}
type RunService struct{ options RunOptions }

func NewRunService(options RunOptions) (*RunService, error) {
	if options.Bridge == nil || options.Sessions == nil || options.Refs == nil || options.Auth == nil || options.Events == nil || options.BaseURL == "" || options.NewHeadlessClient == nil {
		return nil, errors.New("UI run requires actual bridge, sessions, references, auth, events, host base URL and owned HTTP client factory")
	}
	return &RunService{options}, nil
}

// Run follows ui_bridge.rs::run. Grant waiting deliberately does not introduce
// a second owner/settings/pin policy: the eventual native endpoint authorizes
// the resolved operation independently, as it does in the source.
func (s *RunService) Run(ctx context.Context, credential auth.Context, tool string, args any) (any, error) {
	spec := uicommands.ByTool(tool)
	if spec == nil {
		return nil, UIError{"not_found", fmt.Sprintf("unknown UI command '%s'", tool)}
	}
	sid := caller.CallingSession(credential)
	if sid == nil {
		return nil, UIError{"forbidden", "UI control is for agents running in an Otto session (this credential has no session)"}
	}
	session, e := s.options.Sessions.Get(ctx, *sid)
	if e != nil {
		return nil, UIError{"not_found", "the calling session no longer exists"}
	}
	if session.CreatedBy != credential.EffectiveUser.ID {
		return nil, UIError{"forbidden", "UI control drives the session owner's own Otto window"}
	}
	if scope := credential.MCPScope; scope != nil && scope.WorkspaceID != nil && *scope.WorkspaceID != "" && *scope.WorkspaceID != session.WorkspaceID {
		return nil, UIError{"forbidden", fmt.Sprintf("this token is scoped to workspace '%s'", *scope.WorkspaceID)}
	}
	if args == nil {
		args = orderedjson.New()
	} else {
		args = orderedjson.Clone(args)
	}
	if e = uicommands.ValidateArgs(spec.InputSchema, args); e != nil {
		return nil, UIError{"invalid_args", e.Error()}
	}
	session, e = s.ensureGrant(ctx, session, *spec)
	if e != nil {
		return nil, e
	}
	args, e = s.resolveRefs(ctx, credential, session, args)
	if e != nil {
		return nil, e
	}
	device := sessionDevice(session)
	target := Pick(s.options.Bridge.Docs(), session.CreatedBy, device, spec.Module, spec.Name)
	conn := ""
	switch target.Kind {
	case Direct:
		conn = target.ConnID
	case Open:
		openArgs := orderedjson.New()
		openArgs.Set("module", spec.Module)
		openArgs.Set("route", spec.Route)
		openArgs.Set("placement", "side")
		budget := 15 * time.Second
		if open := uicommands.Get("open"); open != nil {
			budget = time.Duration(open.TimeoutMS) * time.Millisecond
		}
		if _, e = s.options.Bridge.Dispatch(ctx, target.ConnID, session, "open", openArgs, budget); e != nil {
			return nil, e
		}
		conn, e = s.waitOpened(ctx, session.CreatedBy, target.WindowID, spec.Module, spec.Name)
		if e != nil {
			return nil, e
		}
		if conn == "" {
			return nil, UIError{"no_ui_client", fmt.Sprintf("opened %s in Otto, but it did not report ready in time — retry", spec.Module)}
		}
	}
	if conn != "" {
		v, e := s.options.Bridge.Dispatch(ctx, conn, session, spec.Name, args, DeadlineFor(*spec, args))
		if e != nil {
			return nil, e
		}
		return WithVisibility(ShapeResult(v), true), nil
	}
	if spec.Headless == nil {
		return nil, UIError{"no_ui_client", "no Otto window is open on the device this session was started from (or it is too old to support this command) — ask the user to open Otto"}
	}
	v, e := s.headless(ctx, credential, session, *spec.Headless, args)
	if e != nil {
		return nil, e
	}
	out := WithVisibility(ShapeResult(v), false).(*orderedjson.Object)
	out.Set("note", "no Otto window can show this right now — ran it in the daemon instead")
	return out, nil
}
func sessionMeta(session sessionmodel.Session) any {
	v, _ := orderedjson.Decode(session.Meta)
	return v
}
func sessionDevice(session sessionmodel.Session) *string {
	raw, _ := get(sessionMeta(session), "client_id")
	if v, ok := raw.(string); ok {
		return &v
	}
	return nil
}

const pendingGrantMessage = "The user hasn't allowed UI control for this session yet — they were asked in Otto; retry after they allow it"

func (s *RunService) ensureGrant(ctx context.Context, session sessionmodel.Session, spec uicommands.Spec) (sessionmodel.Session, error) {
	meta := sessionMeta(session)
	if state := GrantState(meta); state != nil && *state {
		return session, nil
	}
	pending := func(extra string) (sessionmodel.Session, error) {
		return sessionmodel.Session{}, UIError{"pending_grant", pendingGrantMessage + extra}
	}
	if RecentlyDenied(meta, chronotime.Now()) {
		return pending(" (they declined or stopped it moments ago).")
	}
	b := s.options.Bridge
	if !b.UserHasDocs(session.CreatedBy) {
		return pending(" (no Otto window is open right now, so they could not be asked).")
	}
	if b.ShouldRequest(session.ID) {
		_, _ = s.options.Events.Publish(events.UiControlRequested{UserID: session.CreatedBy, WorkspaceID: session.WorkspaceID, SessionID: session.ID, SessionTitle: session.Title, Module: spec.Module, Command: spec.Name})
	}
	asked := chronotime.Now()
	until := time.Now().Add(15 * time.Second)
	for {
		b.mu.Lock()
		changed := b.grant
		b.mu.Unlock()
		if e := waitSignal(ctx, changed, min(500*time.Millisecond, time.Until(until))); e != nil {
			return sessionmodel.Session{}, e
		}
		current, e := s.options.Sessions.Get(ctx, session.ID)
		if e != nil {
			return sessionmodel.Session{}, UIError{"not_found", "the calling session no longer exists"}
		}
		meta = sessionMeta(current)
		state := GrantState(meta)
		if state != nil && *state {
			return current, nil
		}
		if at := GrantDecidedAt(meta); state != nil && !*state && at != nil && !at.Before(asked) {
			return pending(" (they declined it).")
		}
		if !time.Now().Before(until) {
			return pending(".")
		}
	}
}
func waitSignal(ctx context.Context, ch <-chan struct{}, duration time.Duration) error {
	timer := time.NewTimer(max(duration, 0))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	case <-timer.C:
		return nil
	}
}
func (s *RunService) waitOpened(ctx context.Context, user, window, module, command string) (string, error) {
	b := s.options.Bridge
	until := time.Now().Add(10 * time.Second)
	for {
		b.mu.Lock()
		changed := b.presence
		b.mu.Unlock()
		if id := OpenedTarget(b.Docs(), user, window, module, command); id != nil {
			return *id, nil
		}
		if !time.Now().Before(until) {
			return "", nil
		}
		if e := waitSignal(ctx, changed, min(250*time.Millisecond, time.Until(until))); e != nil {
			return "", e
		}
	}
}
func uiFailure(e error) error {
	var domain core.Error
	if errors.As(e, &domain) {
		switch domain.Kind {
		case core.NotFound:
			return UIError{"not_found", domain.Detail}
		case core.Forbidden:
			return UIError{"forbidden", domain.Detail}
		case core.Conflict, core.Invalid:
			return UIError{"invalid_args", domain.Detail}
		}
	}
	return UIError{"failed", redact.RedactText(e.Error()).Value}
}
func set(value any, key string, item any) {
	switch object := value.(type) {
	case *orderedjson.Object:
		object.Set(key, item)
	case map[string]any:
		object[key] = item
	}
}
func (s *RunService) resolveRefs(ctx context.Context, credential auth.Context, session sessionmodel.Session, args any) (any, error) {
	raw, _ := get(args, "connection_id")
	reference, ok := raw.(string)
	if !ok {
		return args, nil
	}
	kind, ok := agentrefs.KindOf("connection")
	if !ok {
		return nil, UIError{"failed", "connection resolver unavailable"}
	}
	candidate, _, e := s.options.Refs.Resolve(ctx, credential, kind, "connection_id", &reference, nil, &session.WorkspaceID)
	if e != nil {
		return nil, uiFailure(e)
	}
	set(args, "connection_id", candidate.ID)
	return args, nil
}
func (s *RunService) headless(ctx context.Context, credential auth.Context, session sessionmodel.Session, which string, args any) (any, error) {
	switch which {
	case "presence":
		docs := []any{}
		device := sessionDevice(session)
		for _, d := range s.options.Bridge.Docs() {
			if d.UserID == session.CreatedBy {
				v := orderedjson.New()
				v.Set("pane", string(d.Pane))
				v.Set("route", d.Route)
				v.Set("module", d.Module)
				v.Set("focused", d.Focused)
				v.Set("visible", d.Visible)
				v.Set("window_id", d.WindowID)
				v.Set("session_device", device == nil || *device == d.ClientID)
				docs = append(docs, v)
			}
		}
		v := orderedjson.New()
		v.Set("documents", docs)
		return v, nil
	case "db_list_connections":
		kind, ok := agentrefs.KindOf("connection")
		if !ok {
			return nil, UIError{"failed", "connection directory unavailable"}
		}
		v, e := s.options.Refs.Directory(ctx, credential, kind, nil, &session.WorkspaceID)
		if e != nil {
			return nil, uiFailure(e)
		}
		query, _ := get(args, "query")
		if q, ok := query.(string); ok && q != "" {
			lower := cases.Lower(language.Und)
			q = lower.String(q)
			raw, _ := get(v, "items")
			if items, ok := raw.([]any); ok {
				keep := []any{}
				for _, item := range items {
					matches := false
					for _, key := range []string{"name", "kind"} {
						raw, _ := get(item, key)
						if text, ok := raw.(string); ok && strings.Contains(lower.String(text), q) {
							matches = true
							break
						}
					}
					if matches {
						keep = append(keep, item)
					}
				}
				set(v, "items", keep)
			}
		}
		return v, nil
	case "db_mcp_query":
		raw, _ := get(args, "connection_id")
		conn, hasConn := raw.(string)
		raw, _ = get(args, "statement")
		statement, hasStatement := raw.(string)
		if !hasConn || !hasStatement || strings.TrimSpace(statement) == "" {
			return nil, UIError{"no_ui_client", "no Otto window is open, and running headless needs `connection_id` + `statement` (a `tab_id` only exists in a window)"}
		}
		body := orderedjson.New()
		body.Set("statement", statement)
		body.Set("max_rows", MaxAgentRows)
		raw, _ = get(args, "database")
		if database, ok := raw.(string); ok && database != "" {
			body.Set("node", "db:"+database)
		}
		spec := uicommands.Get("db_run_query")
		if spec == nil {
			catalog := uicommands.Catalog()
			spec = &catalog[0]
		}
		v, e := s.selfPost(ctx, credential.EffectiveUser.ID, "/api/v1/connections/"+outward.Segment(conn)+"/db/mcp-query", body, DeadlineFor(*spec, args))
		if e != nil {
			return nil, uiFailure(e)
		}
		return v, nil
	default:
		return nil, UIError{"failed", fmt.Sprintf("unknown headless fallback '%s'", which)}
	}
}
func (s *RunService) selfPost(ctx context.Context, user, path string, body any, timeout time.Duration) (any, error) {
	label := "mcp-otto-ui"
	token, _, e := s.options.Auth.IssueAPIToken(ctx, user, &label)
	if e != nil {
		return nil, e
	}
	// Owned cleanup is joined even when the caller cancels its HTTP request.
	defer s.options.Auth.Revoke(context.WithoutCancel(ctx), token)
	client, cleanup, e := s.options.NewHeadlessClient(timeout)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "http client: " + e.Error()}
	}
	if cleanup != nil {
		defer cleanup()
	}
	if client == nil || cleanup == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "http client: factory did not return an owned client"}
	}
	raw, e := orderedjson.Marshal(body)
	if e != nil {
		return nil, e
	}
	request, e := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.options.BaseURL, "/")+path, bytes.NewReader(raw))
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + e.Error()}
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-Otto-Agent", "mcp-outward")
	request.Header.Set("Content-Type", "application/json")
	response, e := client.Do(request)
	if e != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "self-call: " + e.Error()}
	}
	defer response.Body.Close()
	raw, e = io.ReadAll(response.Body)
	if e != nil {
		raw = nil
	} // Source resp.text().await.unwrap_or_default(), including 2xx.
	text := rustutf8.Lossy(raw)
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return outward.ParseSelfOK(text), nil
	}
	kind := core.Upstream
	switch response.StatusCode {
	case 400, 422:
		kind = core.Invalid
	case 403:
		kind = core.Forbidden
	case 404:
		kind = core.NotFound
	case 409:
		kind = core.Conflict
	}
	return nil, core.Error{Kind: kind, Detail: outward.SelfCallError(response.StatusCode, text)}
}
