package sharemanagement

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"
	"strings"

	"otto/internal/access"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/mcp/caller"
	"otto/internal/orderedjson"
	"otto/internal/resourceaccess"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/state"
)

type Options struct {
	Store        *state.Store
	Manager      *sessionmanager.Manager
	Events       *events.Bus
	Secrets      secrets.SecretStore
	Transports   *channels.Transports
	Transport    TransportView
	BaseURL      string
	PrimaryLANIP func() net.IP
	Logger       *slog.Logger
}
type Service struct {
	o         Options
	tokens    *auth.Repo
	roles     *access.RoleChecker
	resources *resourceaccess.Checker
}

func isNil(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return r.IsNil()
	}
	return false
}
func New(o Options) (*Service, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Manager == nil || !o.Manager.DependenciesMatch(o.Store, o.Events) || isNil(o.Secrets) || !o.Transports.Ready() {
		return nil, errors.New("share management requires actual same-state manager, shared secrets and transports")
	}
	if o.Transport != nil && isNil(o.Transport) {
		return nil, errors.New("share management requires concrete optional transport view")
	}
	return &Service{o, auth.New(o.Store), access.NewRoleChecker(o.Store), resourceaccess.New(o.Store)}, nil
}
func (s *Service) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.o.Store == store
}

type CreateShareResponse struct {
	Token             string         `json:"token"`
	URL               string         `json:"url"`
	Info              auth.ShareInfo `json:"info"`
	ReachableRemotely bool           `json:"reachable_remotely"`
	Reach             Reach          `json:"reach"`
}
type MyShare struct {
	auth.ShareInfo
	SessionTitle *string `json:"session_title"`
}

func (s *Service) owner(ctx context.Context, user identity.User, row sessionmodel.Session) error {
	if e := s.resources.Check(ctx, user, row); e != nil {
		return e
	}
	if access.SessionOwnerOrAdmin(ctx, s.roles, user, row.WorkspaceID, row.CreatedBy) {
		return nil
	}
	return core.Error{Kind: core.Forbidden, Detail: "not the session owner or a workspace admin"}
}
func (s *Service) record(ctx context.Context, user, action string, target *string, detail any) {
	var encoded *json.RawMessage
	var e error
	if detail != nil {
		var raw []byte
		raw, e = orderedjson.Marshal(detail)
		d := json.RawMessage(raw)
		encoded = &d
	}
	if e == nil {
		_, e = audit.New(s.o.Store).Insert(ctx, audit.NewAuditEntry{UserID: &user, Action: action, Target: target, Detail: encoded})
	}
	if e != nil && s.o.Logger != nil {
		s.o.Logger.Warn("audit insert failed (best-effort)", "action", action, "error", e)
	}
}
func (s *Service) Mint(ctx context.Context, a auth.Context, id, host string, req CreateShareRequest) (CreateShareResponse, error) {
	fail := func(e error) (CreateShareResponse, error) { return CreateShareResponse{}, e }
	if a.RealUser.ID != a.EffectiveUser.ID {
		return fail(core.Error{Kind: core.Forbidden, Detail: "an impersonated session cannot mint share links"})
	}
	if !caller.IsHuman(a) {
		return fail(core.Error{Kind: core.Forbidden, Detail: "a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"})
	}
	if a.Scope != nil {
		return fail(core.Error{Kind: core.Forbidden, Detail: "a share token cannot mint further share links"})
	}
	row, e := s.o.Manager.Get(ctx, id)
	if e != nil {
		return fail(e)
	}
	if e = s.owner(ctx, a.EffectiveUser, row); e != nil {
		return fail(e)
	}
	role := auth.Role(req.Role)
	if role != auth.Viewer && role != auth.Editor && role != auth.Admin {
		return fail(core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown role '%s'", req.Role)})
	}
	if role == auth.Admin {
		return fail(core.Error{Kind: core.Forbidden, Detail: "a share link cannot grant Admin role"})
	}
	trim := func(v *string) *string {
		if v == nil {
			return nil
		}
		value := strings.TrimSpace(*v)
		if value == "" {
			return nil
		}
		return &value
	}
	label, recipient := trim(req.Label), trim(req.RecipientEmail)
	raw, e := settings.New(s.o.Store).Get(ctx, "share_base_url")
	if e != nil {
		return fail(e)
	}
	var configured *string
	if raw != nil {
		var v string
		if json.Unmarshal(raw, &v) == nil {
			configured = &v
		}
	}
	hostOrigin := OriginFromHost(host)
	var lan *string
	if s.o.Transport != nil {
		if port, live := s.o.Transport.LivePort(); live && !OriginIsRemote(hostOrigin) && s.o.PrimaryLANIP != nil {
			lan = LANListenerOrigin(&port, s.o.PrimaryLANIP())
		}
	}
	resolved := ResolveShareOrigin(configured, hostOrigin, lan)
	if recipient != nil && !resolved.Emailable() {
		why := "this link would only work on this Mac — set a Public link domain (Settings → Sharing) before emailing a share"
		if resolved.Reach == LAN {
			why = "this link only works on this Mac's Wi-Fi network — set a Public link domain (Settings → Sharing) before emailing a share"
		}
		return fail(core.Error{Kind: core.Conflict, Detail: why})
	}
	var token string
	var info auth.ShareInfo
	if recipient != nil {
		sender, password, e := s.verifiedSender(ctx, a.EffectiveUser.ID)
		if e != nil {
			return fail(e)
		}
		duration := int64(3600)
		if req.DurationSeconds != nil {
			duration = *req.DurationSeconds
		}
		var otp string
		token, otp, info, e = s.tokens.IssueShareOTPToken(ctx, a.EffectiveUser.ID, id, role, duration, label, *recipient)
		if e != nil {
			return fail(e)
		}
		link := resolved.Origin + "/#/s/" + id + "/" + token
		if e = s.o.Transports.Gmail(sender, password).Send(ctx, *recipient, "Your Otto access code", otpBody(otp, link)); e != nil {
			_ = s.tokens.RevokeShare(ctx, a.EffectiveUser.ID, info.ID)
			return fail(core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("failed to email the access code to %s: %s", *recipient, e)})
		}
	} else {
		ttl := int64(3600)
		if req.TTLSeconds != nil {
			ttl = *req.TTLSeconds
		}
		token, info, e = s.tokens.IssueShareToken(ctx, a.EffectiveUser.ID, id, role, ttl, label)
		if e != nil {
			return fail(e)
		}
	}
	detail := orderedjson.New()
	detail.Set("share_id", info.ID)
	detail.Set("role", req.Role)
	detail.Set("otp_gated", recipient != nil)
	s.record(ctx, a.EffectiveUser.ID, "share.mint", &id, detail)
	return CreateShareResponse{token, resolved.Origin + "/#/s/" + id + "/" + token, info, resolved.ReachableRemotely, resolved.Reach}, nil
}
func (s *Service) ListSession(ctx context.Context, user identity.User, id string) ([]auth.ShareInfo, error) {
	row, e := s.o.Manager.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	if e = s.owner(ctx, user, row); e != nil {
		return nil, e
	}
	return s.tokens.ListSharesForSession(ctx, id)
}
func (s *Service) ListMine(ctx context.Context, user identity.User) ([]MyShare, error) {
	rows, e := s.tokens.ListSharesForUser(ctx, user.ID)
	if e != nil {
		return nil, e
	}
	out := make([]MyShare, 0, len(rows))
	for _, row := range rows {
		var title *string
		if session, e := s.o.Manager.Get(ctx, row.SessionID); e == nil {
			title = &session.Title
		}
		out = append(out, MyShare{row, title})
	}
	return out, nil
}
func (s *Service) Revoke(ctx context.Context, user identity.User, id string) error {
	notFound := func() error { return core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("share '%s'", id)} }
	var minter string
	var session sql.NullString
	e := s.o.Store.Reader.QueryRowContext(ctx, `SELECT user_id,session_scope FROM auth_sessions WHERE id=? AND kind='share'`, id).Scan(&minter, &session)
	if errors.Is(e, sql.ErrNoRows) {
		return notFound()
	}
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "load share: " + e.Error()}
	}
	if minter != user.ID {
		if !session.Valid {
			return notFound()
		}
		row, e := s.o.Manager.Get(ctx, session.String)
		if e != nil {
			return notFound()
		}
		if e = s.owner(ctx, user, row); e != nil {
			return e
		}
	}
	result, e := s.o.Store.Writer.ExecContext(ctx, `UPDATE auth_sessions SET revoked=1 WHERE id=? AND kind='share'`, id)
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "revoke share: " + e.Error()}
	}
	n, e := result.RowsAffected()
	if e != nil {
		return core.Error{Kind: core.Internal, Detail: "revoke share: " + e.Error()}
	}
	if n == 0 {
		return notFound()
	}
	var targetSession *string
	if session.Valid {
		targetSession = &session.String
		s.o.Manager.Evict(session.String)
	}
	detail := orderedjson.New()
	detail.Set("session_id", targetSession)
	detail.Set("minted_by", minter)
	s.record(ctx, user.ID, "share.revoke", &id, detail)
	return nil
}
func (s *Service) RevokeAll(ctx context.Context, user identity.User) error {
	ids, e := s.tokens.RevokeAllSharesForUser(ctx, user.ID)
	if e != nil {
		return e
	}
	for _, id := range ids {
		s.o.Manager.Evict(id)
	}
	detail := orderedjson.New()
	detail.Set("scope", "all")
	detail.Set("session_count", len(ids))
	s.record(ctx, user.ID, "share.revoke", nil, detail)
	return nil
}
func (s *Service) verifiedSender(ctx context.Context, user string) (string, string, error) {
	return resolveVerifiedSender(ctx, s.o.Store, s.o.Secrets, user)
}
func resolveVerifiedSender(ctx context.Context, store *state.Store, secretStore secrets.SecretStore, user string) (string, string, error) {
	sender, e := channelsrepo.NewEmailSendersRepo(store).Get(ctx, user)
	if e != nil {
		return "", "", credentialError(e)
	}
	if sender == nil || sender.VerifiedAt == nil {
		return "", "", core.Error{Kind: core.Invalid, Detail: "set up a verified email sender first (Settings → Sharing) before creating an OTP share"}
	}
	password, ok, e := secretStore.Get(sender.SecretRef)
	if e != nil {
		return "", "", credentialError(e)
	}
	if !ok {
		return "", "", core.Error{Kind: core.Invalid, Detail: "email sender app password is missing — re-configure your email sender"}
	}
	return sender.GmailAddress, password, nil
}
func otpBody(otp, link string) string {
	if link == "" {
		return "Your Otto access code is: " + otp + "\n\nEnter it on the share link to view the session. The code expires in 10 minutes. If you didn't expect this, ignore this email."
	}
	return "You've been invited to view an Otto session.\n\nOpen: " + link + "\n\nAccess code: " + otp + "\n\nThe code expires in 10 minutes. If you didn't expect this, ignore this email."
}

// SendOTP is the existing authhttp.Mailer's actual verified-owner adapter.
// Extends use code-only text; the locked recipient is supplied by AuthRepo.
func (s *Service) SendOTP(ctx context.Context, user, recipient, otp string) error {
	from, password, e := s.verifiedSender(ctx, user)
	if e != nil {
		return e
	}
	if e = s.o.Transports.Gmail(from, password).Send(ctx, recipient, "Your Otto access code", otpBody(otp, "")); e != nil {
		return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("failed to re-email the access code to %s: %s", recipient, e)}
	}
	return nil
}
