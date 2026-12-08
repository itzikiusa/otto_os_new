package sharemanagement

// These are original source share_api/share_otp repository assertions. Each
// named test keeps its source predicates; using actual selected state needs no
// substitute provider, PTY or business service.
import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/channelsrepo"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/sessionshttp"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSourceOwnerMintsViewerShareAndTokenAuthenticates(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	raw, info, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e := repo.Authenticate(ctx, raw)
	if e != nil || a.Scope == nil {
		t.Fatal(a, e)
	}
	if a.Scope.SessionID != "S1" {
		t.Fatal(a.Scope)
	}
	if a.Scope.Role != auth.Viewer {
		t.Fatal(a.Scope)
	}
	if len(info.TokenPrefix) != 12 {
		t.Fatal(info.TokenPrefix)
	}
	if !strings.Contains("/#/s/"+info.SessionID+"/"+raw, "/#/s/S1/") {
		t.Fatal(info)
	}
}
func TestSourceOwnerMintsEditorShareCarriesEditorScope(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	raw, _, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e := repo.Authenticate(ctx, raw)
	if e != nil || a.Scope == nil || a.Scope.Role != auth.Editor {
		t.Fatal(a, e)
	}
}
func TestSourceMintAdminShareIsRejected(t *testing.T) {
	f := newShareFixture(t)
	if _, _, e := auth.New(f.store).IssueShareToken(context.Background(), f.owner.ID, "S1", auth.Admin, 3600, nil); e == nil {
		t.Fatal("admin-role share must be rejected")
	}
}
func TestSourceRevokedShareTokenCannotAuthenticate(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	raw, info, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.Authenticate(ctx, raw); e != nil {
		t.Fatal("before revoke", e)
	}
	if e = repo.RevokeShare(ctx, f.owner.ID, info.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.Authenticate(ctx, raw); e == nil {
		t.Fatal("after revoke")
	}
}
func TestSourceRevokeAllSharesClearsAllForUser(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	a, _, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := repo.IssueShareToken(ctx, f.owner.ID, "S2", auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	other, _, e := repo.IssueShareToken(ctx, f.other.ID, "S3", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	ids, e := repo.RevokeAllSharesForUser(ctx, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Contains(ids, "S1") {
		t.Fatal(ids)
	}
	if !slices.Contains(ids, "S2") {
		t.Fatal(ids)
	}
	if _, e = repo.Authenticate(ctx, a); e == nil {
		t.Fatal("raw1 must fail")
	}
	if _, e = repo.Authenticate(ctx, b); e == nil {
		t.Fatal("raw2 must fail")
	}
	if _, e = repo.Authenticate(ctx, other); e != nil {
		t.Fatal("other unaffected", e)
	}
}
func TestSourceListSharesReturnsLiveSharesForSession(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	label := "viewer"
	_, a, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, &label)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = repo.IssueShareToken(ctx, f.owner.ID, "S2", auth.Viewer, 3600, nil); e != nil {
		t.Fatal(e)
	}
	if e = repo.RevokeShare(ctx, f.owner.ID, b.ID); e != nil {
		t.Fatal(e)
	}
	rows, e := repo.ListSharesForSession(ctx, "S1")
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	if rows[0].ID != a.ID {
		t.Fatal(rows)
	}
	if rows[0].Role != auth.Viewer {
		t.Fatal(rows)
	}
}
func TestSourceListSharesForUserSpansSessionsAndIsOwnerScoped(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	label := "pair"
	_, a, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, b, e := repo.IssueShareToken(ctx, f.owner.ID, "S2", auth.Editor, 3600, &label)
	if e != nil {
		t.Fatal(e)
	}
	_, gone, e := repo.IssueShareToken(ctx, f.owner.ID, "S3", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.RevokeShare(ctx, f.owner.ID, gone.ID); e != nil {
		t.Fatal(e)
	}
	if _, _, e = repo.IssueShareToken(ctx, f.other.ID, "S1", auth.Viewer, 3600, nil); e != nil {
		t.Fatal(e)
	}
	rows, e := repo.ListSharesForUser(ctx, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	slices.Sort(ids)
	want := []string{a.ID, b.ID}
	slices.Sort(want)
	if !slices.Equal(ids, want) {
		t.Fatal(ids, want)
	}
	if _, e = repo.RevokeAllSharesForUser(ctx, f.owner.ID); e != nil {
		t.Fatal(e)
	}
	rows, e = repo.ListSharesForUser(ctx, f.owner.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	rows, e = repo.ListSharesForUser(ctx, f.other.ID)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
}
func TestSourceShareSessionIDLookupWorks(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	ctx := context.Background()
	_, info, e := repo.IssueShareToken(ctx, f.owner.ID, "SESS-42", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	found, e := repo.ShareSessionID(ctx, f.owner.ID, info.ID)
	if e != nil || found == nil || *found != "SESS-42" {
		t.Fatal(found, e)
	}
	found, e = repo.ShareSessionID(ctx, f.other.ID, info.ID)
	if e != nil || found != nil {
		t.Fatal(found, e)
	}
}
func TestSourceScopedTokenCannotMintOrListShares(t *testing.T) {
	f := newShareFixture(t)
	repo := auth.New(f.store)
	raw, _, e := repo.IssueShareToken(context.Background(), f.owner.ID, "S1", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e := repo.Authenticate(context.Background(), raw)
	if e != nil || a.Scope == nil {
		t.Fatal(a, e)
	}
	h, e := NewHTTP(HTTPOptions{Lifecycle: context.Background(), Service: f.s, Resolve: func(*http.Request) (auth.Context, error) { return a, nil }, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	for _, v := range []struct{ method, path string }{{"POST", "/api/v1/sessions/S1/share"}, {"GET", "/api/v1/sessions/S1/shares"}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(v.method, v.path, nil))
		if w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
func TestSourceOTPMintRequiresVerifiedSender(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	repo := channelsrepo.NewEmailSendersRepo(f.store)
	if _, _, e := f.s.verifiedSender(ctx, f.owner.ID); e == nil {
		t.Fatal("no sender must error")
	} else if status, _ := core.AsProblem(e); status != 400 {
		t.Fatal(e)
	}
	if e := repo.Upsert(ctx, f.owner.ID, "owner@gmail.com", "email-sender-ref"); e != nil {
		t.Fatal(e)
	}
	if e := f.s.o.Secrets.Put("email-sender-ref", "app-pw"); e != nil {
		t.Fatal(e)
	}
	if _, _, e := f.s.verifiedSender(ctx, f.owner.ID); e == nil {
		t.Fatal("unverified sender must error")
	} else if status, _ := core.AsProblem(e); status != 400 {
		t.Fatal(e)
	}
	if e := repo.SetVerified(ctx, f.owner.ID, chronotime.Now()); e != nil {
		t.Fatal(e)
	}
	address, password, e := f.s.verifiedSender(ctx, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if address != "owner@gmail.com" {
		t.Fatal(address)
	}
	if password != "app-pw" {
		t.Fatal("fixture password mismatch")
	}
}
func TestSourceExpiredOTPIsRejected(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	repo := auth.New(f.store)
	token, otp, info, e := repo.IssueShareOTPToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil, "guest@example.com")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE auth_sessions SET otp_expires_at=? WHERE id=?`, time.Now().Unix()-60, info.ID); e != nil {
		t.Fatal(e)
	}
	if valid, e := repo.VerifyShareOTP(ctx, token, otp); e != nil || valid {
		t.Fatal(valid, e)
	}
}
func TestSourceExtendDestinationIsReadFromRowNotRequest(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	repo := auth.New(f.store)
	token, _, _, e := repo.IssueShareOTPToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil, "original@example.com")
	if e != nil {
		t.Fatal(e)
	}
	v, e := repo.ExtendShareOTP(ctx, token)
	if e != nil || v == nil {
		t.Fatal(v, e)
	}
	if v.RecipientEmail != "original@example.com" {
		t.Fatal(v.RecipientEmail)
	}
	if v.OwnerID != f.owner.ID {
		t.Fatal(v.OwnerID)
	}
	if len(v.OTP) != 6 {
		t.Fatal("fresh OTP length")
	}
}
func TestSourcePlainShareHasNoOTPGate(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	repo := auth.New(f.store)
	token, _, e := repo.IssueShareToken(ctx, f.owner.ID, f.session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	a, e := repo.Authenticate(ctx, token)
	if e != nil || a.Scope == nil {
		t.Fatal(a, e)
	}
	if a.Scope.OTPPending {
		t.Fatal("plain share must not be pending")
	}
	h := sourceActualSessionHTTP(t, f, a)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/sessions/"+f.session.ID, nil))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func sourceActualSessionHTTP(t *testing.T, f *shareFixture, a auth.Context) http.Handler {
	t.Helper()
	h, e := sessionshttp.New(sessionshttp.Options{Manager: f.m, Sessions: sessionsrepo.New(f.store), Events: f.s.o.Events, Shutdown: context.Background(), Workspaces: workspaces.New(f.store), Resolve: func(*http.Request) (auth.Context, error) { return a, nil }, Policy: sessionshttp.NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return nil })})
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func TestSourceGetSessionDeniedUntilOTPVerified(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	repo := auth.New(f.store)
	token, otp, info, e := repo.IssueShareOTPToken(ctx, f.owner.ID, f.session.ID, auth.Viewer, 3600, nil, "guest@example.com")
	if e != nil {
		t.Fatal(e)
	}
	status := func(a auth.Context) int {
		h := sourceActualSessionHTTP(t, f, a)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/sessions/"+f.session.ID, nil))
		return w.Code
	}
	a, e := repo.Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	if status(a) != 403 {
		t.Fatal("pending share must not GET own session")
	}
	wrong := "000000"
	if wrong == otp {
		wrong = "111111"
	}
	if verified, e := repo.VerifyShareOTP(ctx, token, wrong); e != nil || verified {
		t.Fatal(verified, e)
	}
	a, e = repo.Authenticate(ctx, token)
	if e != nil || a.Scope == nil || !a.Scope.OTPPending {
		t.Fatal(a, e)
	}
	if verified, e := repo.VerifyShareOTP(ctx, token, otp); e != nil || !verified {
		t.Fatal(verified, e)
	}
	var verifiedAt *int64
	if e = f.store.Reader.QueryRow(`SELECT verified_at FROM auth_sessions WHERE id=?`, info.ID).Scan(&verifiedAt); e != nil || verifiedAt == nil {
		t.Fatal(verifiedAt, e)
	}
	a, e = repo.Authenticate(ctx, token)
	if e != nil || a.Scope == nil || a.Scope.OTPPending {
		t.Fatal(a, e)
	}
	if status(a) != 200 {
		t.Fatal("verified share may GET own session")
	}
	if verified, e := repo.VerifyShareOTP(ctx, token, otp); e != nil || verified {
		t.Fatal("single-use", verified, e)
	}
}
