package sharemanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/netip"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/channels"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/settings"
	"strings"
	"testing"
	"time"
)

func sourcePublicAuth(t *testing.T, f *shareFixture, mailer *OTPMailer) http.Handler {
	t.Helper()
	h, e := authhttp.New(authhttp.Options{Users: identity.New(f.store), Tokens: auth.New(f.store), Mailer: mailer, Limits: authhttp.NewLimits(time.Now), ResolveClient: func(*http.Request) authhttp.ClientIdentity {
		return authhttp.ClientIdentity{IP: netip.MustParseAddr("198.51.100.8")}
	}, Audit: func(ctx context.Context, v authhttp.AuditEntry) {
		var detail *json.RawMessage
		if v.Detail != nil {
			b, e := orderedjson.Marshal(v.Detail)
			if e != nil {
				t.Error(e)
				return
			}
			r := json.RawMessage(b)
			detail = &r
		}
		if _, e := audit.New(f.store).Insert(ctx, audit.NewAuditEntry{UserID: v.UserID, Action: v.Action, Target: v.Target, Detail: detail, IP: v.IP}); e != nil {
			t.Error(e)
		}
	}})
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func sourcePublicCall(h http.Handler, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func sourceCode(t *testing.T, body string) string {
	t.Helper()
	for _, prefix := range []string{"Access code: ", "Your Otto access code is: "} {
		if _, rest, ok := strings.Cut(body, prefix); ok && len(rest) >= 6 {
			return rest[:6]
		}
	}
	t.Fatal("missing source code body")
	return ""
}
func TestSourceExtendEmailsFreshOTPToLockedRecipientAndRepends(t *testing.T) {
	f := newShareFixture(t)
	shareVerifiedSender(t, f)
	ctx := context.Background()
	peer := sharePrivateSMTP(t, true, 2)
	opts := f.s.o
	opts.Transports = channels.NewTransports(channels.TransportOptions{SMTPAddress: peer.address, SMTPHost: "example.com", SMTPTLS: peer.tls})
	s, e := New(opts)
	if e != nil {
		t.Fatal(e)
	}
	if e = settings.New(f.store).Put(ctx, "share_base_url", json.RawMessage(`"https://otto.example.com"`)); e != nil {
		t.Fatal(e)
	}
	recipient, label := "guest@example.com", "for guest"
	v, e := s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost", CreateShareRequest{Role: "viewer", DurationSeconds: func() *int64 { x := int64(3600); return &x }(), Label: &label, RecipientEmail: &recipient})
	if e != nil {
		t.Fatal(e)
	}
	initial, _ := shareMailBody(t, <-peer.messages)
	old := sourceCode(t, initial)
	repo := auth.New(f.store)
	if valid, e := repo.VerifyShareOTP(ctx, v.Token, old); e != nil || !valid {
		t.Fatal(valid, e)
	}
	a, e := repo.Authenticate(ctx, v.Token)
	if e != nil || a.Scope == nil || a.Scope.OTPPending {
		t.Fatal(a, e)
	}
	mailer, e := NewOTPMailer(ctx, f.store, opts.Secrets, opts.Transports)
	if e != nil {
		t.Fatal(e)
	}
	defer mailer.Close()
	h := sourcePublicAuth(t, f, mailer)
	raw, _ := json.Marshal(map[string]string{"token": v.Token, "email": "attacker@example.com"})
	w := sourcePublicCall(h, "/api/v1/share/extend", string(raw))
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if len(peer.messages) != 0 {
		t.Fatal("refused extend mailed")
	}
	if _, e = f.store.Writer.Exec(`UPDATE auth_sessions SET max_expires_at=? WHERE id=?`, time.Now().Unix()-1, v.Info.ID); e != nil {
		t.Fatal(e)
	}
	w = sourcePublicCall(h, "/api/v1/share/extend", string(raw))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	body, header := shareMailBody(t, <-peer.messages)
	if len(peer.messages) != 0 {
		t.Fatal("extend sends exactly one more message")
	}
	to, e := mail.ParseAddress(header.Get("To"))
	if e != nil || to.Address != "guest@example.com" {
		t.Fatal("locked original recipient", to, e)
	}
	fresh := sourceCode(t, body)
	if len(fresh) != 6 {
		t.Fatal("six digits")
	}
	if fresh == old {
		t.Fatal("fresh code differs")
	}
	if body != otpBody(fresh, "") {
		t.Fatal("source code-only extend body")
	}
	a, e = repo.Authenticate(ctx, v.Token)
	if e != nil || a.Scope == nil || !a.Scope.OTPPending {
		t.Fatal(a, e)
	}
	if valid, e := repo.VerifyShareOTP(ctx, v.Token, old); e != nil || valid {
		t.Fatal("old OTP must not work", valid, e)
	}
	if valid, e := repo.VerifyShareOTP(ctx, v.Token, fresh); e != nil || !valid {
		t.Fatal("fresh OTP reopens", valid, e)
	}
	a, e = repo.Authenticate(ctx, v.Token)
	if e != nil || a.Scope == nil || a.Scope.OTPPending {
		t.Fatal(a, e)
	}
	var end *int64
	if e = f.store.Reader.QueryRow(`SELECT max_expires_at FROM auth_sessions WHERE id=?`, v.Info.ID).Scan(&end); e != nil || end == nil {
		t.Fatal(end, e)
	}
	window := *end - time.Now().Unix()
	if window <= 0 {
		t.Fatal(window)
	}
	if window > 12*60*60 {
		t.Fatal(window)
	}
}
func TestSourceExtendRejectsPlainNonOTPShareAndEmailsNothing(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	repo := auth.New(f.store)
	token, _, e := repo.IssueShareToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	mailer, e := NewOTPMailer(ctx, f.store, f.s.o.Secrets, f.s.o.Transports)
	if e != nil {
		t.Fatal(e)
	}
	defer mailer.Close()
	h := sourcePublicAuth(t, f, mailer)
	raw, _ := json.Marshal(map[string]string{"token": token})
	w := sourcePublicCall(h, "/api/v1/share/extend", string(raw))
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.smtp.mu.Lock()
	requests := len(f.smtp.commands)
	f.smtp.mu.Unlock()
	if requests != 0 || len(f.smtp.messages) != 0 {
		t.Fatal("no SMTP request or message for plain share", requests)
	}
	// Any delivery would need sender lookup and fail with a different diagnostic;
	// the absent configured sender cannot be consulted for this non-OTP share.
	if !strings.Contains(w.Body.String(), "this share is not extendable (only email-OTP shares can be extended)") {
		t.Fatal(w.Body.String())
	}
	if rows, e := repo.ListSharesForSession(ctx, "S1"); e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
}

func TestSourceExtendBudgetCapsEachShareIndependently(t *testing.T) {
	f := newShareFixture(t)
	shareVerifiedSender(t, f)
	ctx := context.Background()
	repo := auth.New(f.store)
	peer := sharePrivateSMTP(t, true, 4)
	factory := channels.NewTransports(channels.TransportOptions{SMTPAddress: peer.address, SMTPHost: "example.com", SMTPTLS: peer.tls})
	mailer, e := NewOTPMailer(ctx, f.store, f.s.o.Secrets, factory)
	if e != nil {
		t.Fatal(e)
	}
	defer mailer.Close()
	h := sourcePublicAuth(t, f, mailer)
	a, _, _, e := repo.IssueShareOTPToken(ctx, f.owner.ID, "S1", auth.Viewer, 3600, nil, "guest@example.com")
	if e != nil {
		t.Fatal(e)
	}
	b, _, _, e := repo.IssueShareOTPToken(ctx, f.owner.ID, "S2", auth.Viewer, 3600, nil, "guest@example.com")
	if e != nil {
		t.Fatal(e)
	}
	request := func(token string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]string{"token": token})
		return sourcePublicCall(h, "/api/v1/share/extend", string(raw))
	}
	for i := 0; i < 3; i++ {
		if w := request(a); w.Code != 200 {
			t.Fatal("source first three admissions", i, w.Code, w.Body.String())
		}
		<-peer.messages
	}
	if w := request(a); w.Code != 429 {
		t.Fatal("next extend refused", w.Code, w.Body.String())
	}
	if w := request(b); w.Code != 200 {
		t.Fatal("other share unaffected", w.Code, w.Body.String())
	}
	<-peer.messages
}
