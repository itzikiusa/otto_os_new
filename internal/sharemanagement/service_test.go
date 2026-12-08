package sharemanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"strings"
	"testing"
	"time"
)

type shareFixture struct {
	smtp                        *shareSMTPFixture
	s                           *Service
	store                       *state.Store
	m                           *sessionmanager.Manager
	session                     sessionmodel.Session
	owner, admin, other, minter identity.User
}

func newShareFixture(t *testing.T) *shareFixture {
	t.Helper()
	ctx := context.Background()
	s := shareFeatureStore(t)
	var e error
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('owner','owner','fixture','owner',0,'2026-01-01T00:00:00Z'),('admin','admin','fixture','admin',0,'2026-01-01T00:00:00Z'),('other','other','fixture','other',0,'2026-01-01T00:00:00Z'),('minter','minter','fixture','minter',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','fixture','/private-fixture','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','owner','editor'),('w','admin','admin'),('w','other','editor')`} {
		if _, e = s.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	repo := sessionsrepo.New(s)
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	m := sessionmanager.New(repo, bus, meta.NewRegistry(nil, meta.Host{}), sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir()})
	t.Cleanup(func() {
		if _, e := m.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "claude", Title: "private title", CWD: t.TempDir(), CreatedBy: "owner", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	denySMTP := sharePrivateSMTP(t, false, 1)
	service, e := New(Options{Store: s, Manager: m, Events: bus, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{SMTPAddress: denySMTP.address, SMTPHost: "example.com", SMTPTLS: denySMTP.tls}), BaseURL: "http://127.0.0.1:7700"})
	if e != nil {
		t.Fatal(e)
	}
	get := func(id string) identity.User {
		u, e := identity.New(s).Get(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		return u
	}
	return &shareFixture{denySMTP, service, s, m, row, get("owner"), get("admin"), get("other"), get("minter")}
}
func TestShareActualOwnerMintRoleTrimOriginAndAudit(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	label := " label "
	ttl := int64(1)
	result, e := f.s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost:7700", CreateShareRequest{Role: "viewer", TTLSeconds: &ttl, Label: &label})
	if e != nil {
		t.Fatal(e)
	}
	if result.Info.Role != auth.Viewer || result.Info.Label == nil || *result.Info.Label != "label" || result.Reach != Local || result.ReachableRemotely || !strings.HasPrefix(result.URL, "http://localhost:7700/#/s/"+f.session.ID+"/") {
		t.Fatal(result)
	}
	a, e := auth.New(f.store).Authenticate(ctx, result.Token)
	if e != nil || a.Scope == nil || a.Scope.SessionID != f.session.ID || a.Scope.Role != auth.Viewer {
		t.Fatal(a, e)
	}
	var action string
	if e = f.store.Reader.QueryRow(`SELECT action FROM audit_log`).Scan(&action); e != nil || action != "share.mint" {
		t.Fatal(action, e)
	}
	var detail string
	if e = f.store.Reader.QueryRow(`SELECT detail FROM audit_log WHERE action='share.mint'`).Scan(&detail); e != nil {
		t.Fatal(e)
	}
	expected := fmt.Sprintf(`{"share_id":%q,"role":"viewer","otp_gated":false}`, result.Info.ID)
	if detail != expected {
		t.Fatalf("source daemon preserve_order audit detail got%s want%s", detail, expected)
	}
	if _, e = f.s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost", CreateShareRequest{Role: "admin"}); e == nil {
		t.Fatal("admin role minted")
	}
	if _, e = f.s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost", CreateShareRequest{Role: "VIEWER"}); e == nil || !strings.Contains(e.Error(), "unknown role 'VIEWER'") {
		t.Fatal(e)
	}
}
func TestSourceSessionOwnerRevokesLinkAnotherUserMinted(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	raw, info, e := auth.New(f.store).IssueShareToken(ctx, f.minter.ID, f.session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = auth.New(f.store).Authenticate(ctx, raw); e != nil {
		t.Fatal(e)
	}
	ev := f.m.EvictSignal(f.session.ID)
	defer ev.Close()
	if e = f.s.Revoke(ctx, f.owner, info.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = auth.New(f.store).Authenticate(ctx, raw); e == nil {
		t.Fatal("revoked link works")
	}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e = ev.Recv(wait); e != nil {
		t.Fatal("actual viewers not evicted", e)
	}
}
func TestSourceMinterRevokesOwnLinkIdempotently(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	raw, info, e := auth.New(f.store).IssueShareToken(ctx, f.minter.ID, f.session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		if e = f.s.Revoke(ctx, f.minter, info.ID); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = auth.New(f.store).Authenticate(ctx, raw); e == nil {
		t.Fatal("revoked works")
	}
}
func TestSourceUnrelatedMemberCannotRevokeAndUnknownIDIs404(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	raw, info, e := auth.New(f.store).IssueShareToken(ctx, f.minter.ID, f.session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.s.Revoke(ctx, f.other, info.ID); e == nil || !strings.Contains(e.Error(), "not the session owner or a workspace admin") {
		t.Fatal(e)
	}
	if _, e = auth.New(f.store).Authenticate(ctx, raw); e != nil {
		t.Fatal("refusal changed link", e)
	}
	if e = f.s.Revoke(ctx, f.other, "missing"); e == nil || !strings.Contains(e.Error(), "share 'missing'") {
		t.Fatal(e)
	}
}
func TestShareActualListsRevokeAllAndLocalOTPRefusal(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	if _, _, e := auth.New(f.store).IssueShareToken(ctx, f.owner.ID, f.session.ID, auth.Editor, 3600, nil); e != nil {
		t.Fatal(e)
	}
	rows, e := f.s.ListSession(ctx, f.admin, f.session.ID)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	if _, e = f.s.ListSession(ctx, f.other, f.session.ID); e == nil {
		t.Fatal("unrelated list")
	}
	mine, e := f.s.ListMine(ctx, f.owner)
	if e != nil || len(mine) != 1 || mine[0].SessionTitle == nil || *mine[0].SessionTitle != "private title" {
		t.Fatal(mine, e)
	}
	if e = f.s.RevokeAll(ctx, f.owner); e != nil {
		t.Fatal(e)
	}
	rows, e = f.s.ListSession(ctx, f.owner, f.session.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	recipient := "fixture@example.invalid"
	if _, e = f.s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost", CreateShareRequest{Role: "viewer", RecipientEmail: &recipient}); e == nil || !strings.Contains(e.Error(), "set a Public link domain") {
		t.Fatal(e)
	}
	if e = settings.New(f.store).Put(ctx, "share_base_url", json.RawMessage(`"https://fixture.example.invalid"`)); e != nil {
		t.Fatal(e)
	}
	if _, e = f.s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost", CreateShareRequest{Role: "viewer", RecipientEmail: &recipient}); e == nil || !strings.Contains(e.Error(), "set up a verified email sender first") {
		t.Fatal(e)
	}
	var count int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM auth_sessions WHERE kind='share' AND revoked=0`).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed OTP guard minted", count, e)
	}
}
