// Package connectionshttp ports the saved connection service and HTTP surface.
// Execution engines and the shared authorization policy must be supplied by the
// daemon; this package never substitutes a successful remote/session response.
package connectionshttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secrets"
	"strings"
	"sync"
	"unicode/utf8"
)

type Policy interface {
	Feature(context.Context, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
	Enforced(context.Context, string) (bool, error)
	Authorize(context.Context, auth.Context, connectionsrepo.Connection, string) error
	OwnerPrivate(context.Context) (bool, error)
	InitializeOwner(context.Context, auth.Context, connectionsrepo.Connection, []string) error
}
type TestResponse struct {
	OK           bool    `json:"ok"`
	LatencyMS    *uint64 `json:"latency_ms"`
	Message      string  `json:"message"`
	WarnArgv     bool    `json:"warn_argv"`
	WarnKeyPerms *string `json:"warn_key_perms,omitempty"`
	Hint         *string `json:"hint,omitempty"`
}
type Options struct {
	Repo     *connectionsrepo.ConnectionsRepo
	Secrets  secrets.SecretStore
	Policy   Policy
	Resolve  func(*http.Request) (auth.Context, error)
	Validate func(connectionsrepo.ConnectionKind, json.RawMessage, bool) error
	Open     func(context.Context, auth.Context, connectionsrepo.Connection, string, *string, *string) (json.RawMessage, error)
	// NativeDBTest uses the shared DB Explorer before reading any CLI secret.
	NativeDBTest          func(context.Context, auth.Context, connectionsrepo.Connection) (TestResponse, error)
	Test                  func(context.Context, auth.Context, connectionsrepo.Connection, *string) (TestResponse, error)
	TestUnsaved           func(context.Context, auth.Context, connectionsrepo.ConnectionKind, json.RawMessage) (TestResponse, error)
	ForgetSecret          func(string)
	CloseConnection       func(context.Context, string)
	KeyPermissionsWarning func(json.RawMessage) *string
}
type handler struct {
	o           Options
	credentials sync.Mutex
}

func New(o Options) (http.Handler, error) {
	if o.Repo == nil || o.Secrets == nil || o.Policy == nil || o.Resolve == nil || o.Validate == nil {
		return nil, errors.New("connections require repository, secrets, shared policy, auth resolver and source validator")
	}
	return &handler{o: o}, nil
}

type upsert struct {
	Name                            string
	Kind                            connectionsrepo.ConnectionKind
	Params                          json.RawMessage
	Secret, FirstCommand, SectionID *string
	Environment                     *connectionsrepo.Environment
	ReadOnly                        *bool
}

var ownerOperations = []string{"discover", "configure", "manage_access", "shell", "sftp_read", "sftp_write", "db_browse", "db_query", "db_export", "db_data", "db_schema", "change_submit", "change_approve", "change_execute"}

func invalid(s string) error                        { return core.Error{Kind: core.Invalid, Detail: s} }
func forbidden(s string) error                      { return core.Error{Kind: core.Forbidden, Detail: s} }
func internal(s string) error                       { return core.Error{Kind: core.Internal, Detail: s} }
func root(a auth.Context, ctx context.Context) bool { return a.EffectiveUser.IsRoot }
func normalize(req *upsert) error {
	if req.Kind != connectionsrepo.Mongodb {
		return nil
	}
	params, e := paramsMap(req.Params)
	if e != nil {
		return nil
	}
	uri, ok := params["conn_string"].(string)
	if !ok {
		return nil
	}
	template, password, found, e := extractPassword(uri)
	if e != nil {
		return e
	}
	if found {
		params["conn_string"] = template
		req.Params, _ = json.Marshal(params)
		if req.Secret == nil {
			req.Secret = &password
		}
	}
	return nil
}
func paramsMap(raw json.RawMessage) (map[string]any, error) {
	var v map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	e := d.Decode(&v)
	return v, e
}
func extractPassword(uri string) (string, string, bool, error) {
	scheme := strings.Index(uri, "://")
	if scheme < 0 {
		return "", "", false, nil
	}
	start := scheme + 3
	end := len(uri)
	if n := strings.IndexAny(uri[start:], "/?#"); n >= 0 {
		end = start + n
	}
	at := strings.LastIndex(uri[start:end], "@")
	if at < 0 {
		return "", "", false, nil
	}
	at += start
	colon := strings.IndexByte(uri[start:at], ':')
	if colon < 0 {
		return "", "", false, nil
	}
	colon += start
	raw := uri[colon+1 : at]
	if raw == "{secret}" {
		return "", "", false, nil
	}
	password, e := url.PathUnescape(raw)
	if e != nil {
		return "", "", false, invalid("invalid percent encoding in URI password")
	}
	if !utf8.ValidString(password) {
		return "", "", false, invalid("URI password must be UTF-8")
	}
	if password == "{secret}" {
		return "", "", false, nil
	}
	return uri[:colon+1] + "{secret}" + uri[at:], password, true, nil
}
func (h *handler) get(ctx context.Context, id string) (connectionsrepo.Connection, error) {
	c, e := h.o.Repo.Get(ctx, id)
	if e != nil {
		return c, e
	}
	needMongo := false
	if c.Kind == connectionsrepo.Mongodb {
		if p, pe := paramsMap(c.Params); pe == nil {
			uri, _ := p["conn_string"].(string)
			_, _, found, ue := extractPassword(uri)
			if ue != nil {
				return connectionsrepo.Connection{}, ue
			}
			needMongo = found
		}
	}
	needTLS := hasInlineTLSClientKey(c.Params)
	if !needMongo && !needTLS {
		return redactTLSClientKey(c), nil
	}
	h.credentials.Lock()
	defer h.credentials.Unlock()
	c, e = h.o.Repo.Get(ctx, id)
	if e != nil {
		return c, e
	}
	p, e := paramsMap(c.Params)
	if e != nil {
		return redactTLSClientKey(c), e
	}
	var u connectionsrepo.Update
	var changed bool
	var secretKey string
	oldSecretRef := c.SecretRef
	if c.Kind == connectionsrepo.Mongodb {
		uri, _ := p["conn_string"].(string)
		template, pw, found, ue := extractPassword(uri)
		if ue != nil {
			return connectionsrepo.Connection{}, ue
		}
		if found {
			secretKey = "conn-" + id + "-" + core.NewID()
			if e = h.o.Secrets.Put(secretKey, pw); e != nil {
				return connectionsrepo.Connection{}, e
			}
			p["conn_string"] = template
			u.SecretRef = connectionsrepo.NullableString{Set: true, Value: &secretKey}
			changed = true
		}
	}
	var tlsKey string
	oldTLSKeyRef := tlsClientKeyRef(c.Params)
	var clearOldTLSKey bool
	if hasInlineTLSClientKey(c.Params) {
		encodedSoFar, me := json.Marshal(p)
		if me != nil {
			if secretKey != "" {
				h.reclaim(secretKey)
			}
			return connectionsrepo.Connection{}, me
		}
		sanitized, inlineKey, _, clearOld := prepareTLSClientKeyUpdate(json.RawMessage(encodedSoFar), oldTLSKeyRef)
		clearOldTLSKey = clearOld
		if inlineKey != nil {
			tlsKey = "conn-" + id + "-tls-client-key-" + core.NewID()
			if e = h.o.Secrets.Put(tlsKey, *inlineKey); e != nil {
				if secretKey != "" {
					h.reclaim(secretKey)
				}
				return connectionsrepo.Connection{}, e
			}
			sanitized, me = setTLSClientKeyRef(sanitized, tlsKey)
			if me != nil {
				h.reclaim(tlsKey)
				if secretKey != "" {
					h.reclaim(secretKey)
				}
				return connectionsrepo.Connection{}, me
			}
		}
		p, e = paramsMap(sanitized)
		if e != nil {
			if tlsKey != "" {
				h.reclaim(tlsKey)
			}
			if secretKey != "" {
				h.reclaim(secretKey)
			}
			return connectionsrepo.Connection{}, e
		}
		changed = true
	}
	if !changed {
		return redactTLSClientKey(c), nil
	}
	encoded, e := json.Marshal(p)
	if e != nil {
		if tlsKey != "" {
			h.reclaim(tlsKey)
		}
		if secretKey != "" {
			h.reclaim(secretKey)
		}
		return connectionsrepo.Connection{}, e
	}
	raw := json.RawMessage(encoded)
	u.Params = &raw
	updated, e := h.o.Repo.Update(ctx, id, u)
	if e != nil {
		if tlsKey != "" {
			h.reclaim(tlsKey)
		}
		if secretKey != "" {
			h.reclaim(secretKey)
		}
		return connectionsrepo.Connection{}, e
	}
	if secretKey != "" && oldSecretRef != nil && *oldSecretRef != secretKey {
		h.reclaim(*oldSecretRef)
	}
	if tlsKey != "" {
		if oldTLSKeyRef != "" && oldTLSKeyRef != tlsKey {
			h.reclaim(oldTLSKeyRef)
		}
	} else if clearOldTLSKey && oldTLSKeyRef != "" {
		h.reclaim(oldTLSKeyRef)
	}
	return redactTLSClientKey(updated), nil
}
func (h *handler) reclaim(key string) {
	if e := h.o.Secrets.Delete(key); e != nil {
		slog.Warn("failed to reclaim connection credential", "error", e)
	}
}
func (h *handler) create(ctx context.Context, a auth.Context, ws *string, req upsert) (connectionsrepo.Connection, error) {
	var actorErr error
	a, actorErr = h.refreshActor(ctx, a)
	if actorErr != nil {
		return connectionsrepo.Connection{}, actorErr
	}
	if !root(a, ctx) || a.EffectiveUser.Disabled {
		return connectionsrepo.Connection{}, forbidden("root must provision native connection identities and credentials before they can be delegated")
	}
	if e := normalize(&req); e != nil {
		return connectionsrepo.Connection{}, e
	}
	sanitizedParams, tlsClientKey, _, _ := prepareTLSClientKeyUpdate(req.Params, "")
	req.Params = sanitizedParams
	if e := h.o.Validate(req.Kind, req.Params, req.Secret != nil); e != nil {
		return connectionsrepo.Connection{}, e
	}
	env := connectionsrepo.Dev
	if req.Environment != nil {
		env = *req.Environment
	}
	ro := false
	if req.ReadOnly != nil {
		ro = *req.ReadOnly
	}
	c, e := h.o.Repo.Create(ctx, connectionsrepo.NewConnection{WorkspaceID: ws, Name: req.Name, Kind: req.Kind, Params: req.Params, FirstCommand: req.FirstCommand, SectionID: req.SectionID, Environment: env, ReadOnly: ro, CreatedBy: a.EffectiveUser.ID})
	if e != nil {
		return c, e
	}
	if e = h.o.Policy.InitializeOwner(ctx, a, c, append([]string(nil), ownerOperations...)); e != nil {
		return c, e
	}
	if req.Secret == nil && tlsClientKey == nil {
		return redactTLSClientKey(c), nil
	}
	var u connectionsrepo.Update
	var secretKey, tlsKey string
	if req.Secret != nil {
		secretKey = "conn-" + c.ID
		if e = h.o.Secrets.Put(secretKey, *req.Secret); e != nil {
			return connectionsrepo.Connection{}, e
		}
		u.SecretRef = connectionsrepo.NullableString{Set: true, Value: &secretKey}
	}
	if tlsClientKey != nil {
		tlsKey = "conn-" + c.ID + "-tls-client-key"
		if e = h.o.Secrets.Put(tlsKey, *tlsClientKey); e != nil {
			if secretKey != "" {
				h.reclaim(secretKey)
			}
			return connectionsrepo.Connection{}, e
		}
		updatedParams, me := setTLSClientKeyRef(c.Params, tlsKey)
		if me != nil {
			h.reclaim(tlsKey)
			if secretKey != "" {
				h.reclaim(secretKey)
			}
			return connectionsrepo.Connection{}, me
		}
		u.Params = &updatedParams
	}
	updated, e := h.o.Repo.Update(ctx, c.ID, u)
	if e != nil {
		if secretKey != "" {
			h.reclaim(secretKey)
		}
		if tlsKey != "" {
			h.reclaim(tlsKey)
		}
		return connectionsrepo.Connection{}, e
	}
	return redactTLSClientKey(updated), nil
}
func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	d := json.NewDecoder(bytes.NewReader(a))
	d.UseNumber()
	if d.Decode(&x) != nil {
		return false
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&y) != nil {
		return false
	}
	aa, _ := json.Marshal(x)
	bb, _ := json.Marshal(y)
	return bytes.Equal(aa, bb)
}
func sameOptional(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }
func (h *handler) update(ctx context.Context, a auth.Context, id string, req upsert) (connectionsrepo.Connection, error) {
	if e := h.authorize(ctx, a, id, "configure"); e != nil {
		return connectionsrepo.Connection{}, e
	}
	if _, e := h.get(ctx, id); e != nil {
		return connectionsrepo.Connection{}, e
	}
	h.credentials.Lock()
	defer h.credentials.Unlock()
	old, e := h.o.Repo.Get(ctx, id)
	if e != nil {
		return old, e
	}
	if old.Kind != req.Kind {
		return old, invalid("connection kind cannot be changed — create a new connection")
	}
	a, e = h.refreshActor(ctx, a)
	if e != nil {
		return old, e
	}
	enforced, e := h.o.Policy.Enforced(ctx, id)
	if e != nil {
		return old, e
	}
	if enforced && !root(a, ctx) && (!sameJSON(req.Params, old.Params) || req.Secret != nil || !sameOptional(req.FirstCommand, old.FirstCommand) || (req.Environment != nil && *req.Environment != old.Environment) || (req.ReadOnly != nil && *req.ReadOnly != old.ReadOnly)) {
		return old, forbidden("root must change connection identity, credentials, commands or environment protections")
	}
	if e = normalize(&req); e != nil {
		return old, e
	}
	oldTLSKeyRef := tlsClientKeyRef(old.Params)
	sanitizedParams, tlsClientKey, _, clearOldTLSKey := prepareTLSClientKeyUpdate(req.Params, oldTLSKeyRef)
	req.Params = sanitizedParams
	if e = h.o.Validate(req.Kind, req.Params, req.Secret != nil || old.SecretRef != nil); e != nil {
		return old, e
	}
	var fresh *string
	if req.Secret != nil {
		key := "conn-" + id + "-" + core.NewID()
		if e = h.o.Secrets.Put(key, *req.Secret); e != nil {
			return old, e
		}
		fresh = &key
	}
	var freshTLSKey *string
	if tlsClientKey != nil {
		key := "conn-" + id + "-tls-client-key-" + core.NewID()
		if e = h.o.Secrets.Put(key, *tlsClientKey); e != nil {
			if fresh != nil {
				h.reclaim(*fresh)
			}
			return old, e
		}
		freshTLSKey = &key
		updatedParams, me := setTLSClientKeyRef(req.Params, key)
		if me != nil {
			h.reclaim(key)
			if fresh != nil {
				h.reclaim(*fresh)
			}
			return old, me
		}
		req.Params = updatedParams
	}
	u := connectionsrepo.Update{Name: &req.Name, Params: &req.Params, FirstCommand: connectionsrepo.NullableString{Set: true, Value: req.FirstCommand}, SectionID: connectionsrepo.NullableString{Set: true, Value: req.SectionID}, Environment: req.Environment, ReadOnly: req.ReadOnly}
	if fresh != nil {
		u.SecretRef = connectionsrepo.NullableString{Set: true, Value: fresh}
	}
	c, e := h.o.Repo.Update(ctx, id, u)
	if fresh != nil {
		if e != nil {
			h.reclaim(*fresh)
		} else if old.SecretRef != nil {
			h.reclaim(*old.SecretRef)
		}
	}
	if freshTLSKey != nil {
		if e != nil {
			h.reclaim(*freshTLSKey)
		} else if oldTLSKeyRef != "" {
			h.reclaim(oldTLSKeyRef)
		}
	} else if clearOldTLSKey && e == nil && oldTLSKeyRef != "" {
		h.reclaim(oldTLSKeyRef)
	}
	if e != nil {
		return connectionsrepo.Connection{}, e
	}
	return redactTLSClientKey(c), nil
}
func (h *handler) authorize(ctx context.Context, a auth.Context, id, op string) error {
	c, e := h.o.Repo.Get(ctx, id)
	if e != nil {
		return e
	}
	return h.o.Policy.Authorize(ctx, a, c, op)
}
func (h *handler) visible(ctx context.Context, a auth.Context, c connectionsrepo.Connection) (connectionsrepo.Connection, error) {
	if e := h.o.Policy.Authorize(ctx, a, c, "discover"); e != nil {
		return c, e
	}
	if h.o.Policy.Authorize(ctx, a, c, "configure") != nil {
		c.Params = json.RawMessage(`{}`)
		c.SecretRef = nil
		c.FirstCommand = nil
		return c, nil
	}
	return h.get(ctx, c.ID)
}
func (h *handler) list(ctx context.Context, a auth.Context, ws string) ([]connectionsrepo.Connection, error) {
	private, e := h.o.Policy.OwnerPrivate(ctx)
	if e != nil {
		return nil, e
	}
	a, e = h.refreshActor(ctx, a)
	if e != nil {
		return nil, e
	}
	rows, e := h.o.Repo.ListVisible(ctx, ws)
	if e != nil {
		return nil, e
	}
	out := make([]connectionsrepo.Connection, 0, len(rows))
	for _, c := range rows {
		enforced, e := h.o.Policy.Enforced(ctx, c.ID)
		if e != nil {
			return nil, e
		}
		if !enforced {
			if private && !root(a, ctx) && c.CreatedBy != a.EffectiveUser.ID {
				continue
			}
			c, e = h.get(ctx, c.ID)
		} else {
			c, e = h.visible(ctx, a, c)
		}
		if e != nil {
			var domain core.Error
			if errors.As(e, &domain) && (domain.Kind == core.NotFound || enforced && domain.Kind == core.Forbidden) {
				continue
			}
			return nil, e
		}
		out = append(out, c)
	}
	return out, nil
}

func (h *handler) refreshActor(ctx context.Context, a auth.Context) (auth.Context, error) {
	u, e := identity.New(h.o.Repo.Pool()).Get(ctx, a.EffectiveUser.ID)
	if e != nil {
		return a, e
	}
	a.EffectiveUser = u
	return a, nil
}
func materializeValue(raw json.RawMessage) (json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if e := d.Decode(&v); e != nil {
		return nil, invalid("invalid connection params")
	}
	b, e := json.Marshal(v)
	return json.RawMessage(b), e
}
