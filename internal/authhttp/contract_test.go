package authhttp_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/identity"
	"otto/internal/rbac"
	"otto/internal/state"
)

// Password work is injected ONLY in HTTP fixtures. Real PHC/Argon2 behavior is
// independently owned by rbac; bounded-verifier errors must survive this seam.
type fixture struct {
	h        http.Handler
	options  authhttp.Options
	store    *state.Store
	users    *identity.Repo
	tokens   *auth.Repo
	mu       sync.Mutex
	audits   []authhttp.AuditEntry
	verified []string
	busy     bool
}

func setup(t *testing.T) *fixture { return setupWith(t, nil) }
func setupWith(t *testing.T, configure func(*authhttp.Options)) *fixture {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &fixture{store: s, users: identity.New(s), tokens: auth.New(s)}
	options := authhttp.Options{
		Users: f.users, Tokens: f.tokens,
		Limits:       authhttp.NewLimits(time.Now),
		HashPassword: func(s string) (string, error) { return "fixture-only:" + s, nil },
		VerifyPassword: func(_ context.Context, password, hash string) (bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.verified = append(f.verified, hash)
			if f.busy {
				return false, rbac.ErrVerifySaturated
			}
			return hash == "fixture-only:"+password, nil
		},
		Audit: func(_ context.Context, e authhttp.AuditEntry) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.audits = append(f.audits, e)
		},
		// Trust decisions belong to the source-equivalent host guard. These
		// fixture requests carry the resolved identity as server context data.
		ResolveClient: func(r *http.Request) authhttp.ClientIdentity {
			if r.RemoteAddr == "127.0.0.1:1234" && r.Host == "localhost" {
				return authhttp.ClientIdentity{IP: netip.MustParseAddr("127.0.0.1"), Local: true}
			}
			p, _ := netip.ParseAddrPort(r.RemoteAddr)
			return authhttp.ClientIdentity{IP: p.Addr()}
		},
	}
	if configure != nil {
		configure(&options)
	}
	f.options = options
	f.h, err = authhttp.New(options)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) request(t *testing.T, method, path, body, token, peer, host string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = peer
	r.Host = host
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("X-Forwarded-For", "192.0.2.250")
	r.Header.Set("X-Real-IP", "192.0.2.251")
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func (f *fixture) call(t *testing.T, method, path, body, token string) *httptest.ResponseRecorder {
	return f.request(t, method, path, body, token, "198.51.100.8:1234", "otto.example.invalid")
}
func status(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("HTTP %d want %d: %s", w.Code, want, w.Body.String())
	}
}
func object(t *testing.T, w *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var out map[string]json.RawMessage
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func secret(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	v := object(t, w)
	var s string
	if e := json.Unmarshal(v["token"], &s); e != nil || s == "" {
		t.Fatalf("missing token: %s", w.Body.String())
	}
	return s
}
func root(t *testing.T, f *fixture) string {
	t.Helper()
	w := f.call(t, "POST", "/api/v1/onboarding/root", `{"password":"correct password"}`, "")
	status(t, w, 200)
	return secret(t, w)
}

func TestFirstUserPublicContractAndOneWinner(t *testing.T) {
	f := setup(t)
	w := f.call(t, "POST", "/api/v1/onboarding/root", `{"password":"123456789"}`, "")
	status(t, w, 400)
	token := root(t, f)
	w = f.call(t, "POST", "/api/v1/onboarding/root", `{"password":"short"}`, "")
	status(t, w, 409)
	w = f.call(t, "GET", "/api/v1/auth/me", "", token)
	status(t, w, 200)
	v := object(t, w)
	var u identity.User
	if e := json.Unmarshal(v["user"], &u); e != nil {
		t.Fatal(e)
	}
	if u.Username != "root" || u.DisplayName != "Root" || !u.IsRoot {
		t.Fatalf("wrong root: %+v", u)
	}
	if strings.Contains(w.Body.String(), "password_hash") {
		t.Fatal("password hash leaked")
	}
}

func TestOnboardingUnicodeAndNonblankDisplayPreserved(t *testing.T) {
	f := setup(t)
	w := f.call(t, "POST", "/api/v1/onboarding/root", `{"password":"אבגדהוזחטי","display_name":"  Owner  "}`, "")
	status(t, w, 200)
	v := object(t, w)
	var u identity.User
	_ = json.Unmarshal(v["user"], &u)
	if u.DisplayName != "  Owner  " {
		t.Fatalf("display normalized: %q", u.DisplayName)
	}
}

func TestLoginFifthFailureLocksAndDesktopCarveout(t *testing.T) {
	f := setup(t)
	_ = root(t, f)
	for i := 1; i <= 5; i++ {
		peer := netip.AddrPortFrom(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}), 1234).String()
		w := f.request(t, "POST", "/api/v1/auth/login", `{"username":"root","password":"wrong"}`, "", peer, "otto.example.invalid")
		want := 401
		if i == 5 {
			want = 429
		}
		status(t, w, want)
		if i == 5 && w.Header().Get("Retry-After") == "" {
			t.Fatal("lockout lacks Retry-After")
		}
	}
	w := f.request(t, "POST", "/api/v1/auth/login", `{"username":"root","password":"correct password"}`, "", "127.0.0.1:1234", "otto.example.invalid")
	status(t, w, 429)
	w = f.request(t, "POST", "/api/v1/auth/login", `{"username":"root","password":"correct password"}`, "", "127.0.0.1:1234", "localhost")
	status(t, w, 200)
	if len(f.audits) != 6 || f.audits[4].Action != "login.lockout" || f.audits[5].Action != "login.success" {
		t.Fatalf("audit sequence %+v", f.audits)
	}
}

func TestUnknownAndDisabledStillPayVerifierAndBusyIsNotFailure(t *testing.T) {
	f := setup(t)
	_ = root(t, f)
	w := f.call(t, "POST", "/api/v1/auth/login", `{"username":"absent","password":"wrong"}`, "")
	status(t, w, 401)
	if len(f.verified) != 1 || f.verified[0] == "" {
		t.Fatal("unknown username skipped dummy verification")
	}
	u, e := f.users.Create(context.Background(), "disabled", "fixture-only:correct password", "Disabled", false)
	if e != nil {
		t.Fatal(e)
	}
	d := true
	if _, e = f.users.Update(context.Background(), u.ID, nil, nil, &d); e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "POST", "/api/v1/auth/login", `{"username":"disabled","password":"correct password"}`, "")
	status(t, w, 401)
	if len(f.verified) != 2 {
		t.Fatal("disabled username skipped verification")
	}
	f.busy = true
	for i := 0; i < 8; i++ {
		w = f.call(t, "POST", "/api/v1/auth/login", `{"username":"root","password":"correct password"}`, "")
		status(t, w, 503)
		if w.Header().Get("Retry-After") != "1" {
			t.Fatal("busy retry mismatch")
		}
	}
	f.busy = false
	w = f.call(t, "POST", "/api/v1/auth/login", `{"username":"root","password":"correct password"}`, "")
	status(t, w, 200)
}

func TestBearerCaseQueryRejectionAndLogoutRevocation(t *testing.T) {
	f := setup(t)
	token := root(t, f)
	for _, prefix := range []string{"Bearer ", "bearer "} {
		r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
		r.Header.Set("Authorization", prefix+token)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		status(t, w, 200)
	}
	for _, prefix := range []string{"BEARER ", "Bearer"} {
		r := httptest.NewRequest("GET", "/api/v1/auth/me", nil)
		r.Header.Set("Authorization", prefix+token)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		status(t, w, 401)
	}
	w := f.call(t, "GET", "/api/v1/auth/me?token="+token, "", "")
	status(t, w, 401)
	w = f.call(t, "POST", "/api/v1/auth/logout", "", token)
	status(t, w, 204)
	if w.Body.Len() != 0 {
		t.Fatal("logout body must be empty")
	}
	w = f.call(t, "GET", "/api/v1/auth/me", "", token)
	status(t, w, 401)
}

func TestMePreservesRealAndEffectiveIdentityAndPATRefusal(t *testing.T) {
	f := setup(t)
	_ = root(t, f)
	a, e := f.users.GetByUsername(context.Background(), "root")
	if e != nil {
		t.Fatal(e)
	}
	b, e := f.users.Create(context.Background(), "target", "fixture-only:correct password", "Target", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.IssueImpersonationToken(context.Background(), a.User.ID, b.ID, time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	w := f.call(t, "GET", "/api/v1/auth/me", "", token)
	status(t, w, 200)
	v := object(t, w)
	var effective, real identity.User
	_ = json.Unmarshal(v["user"], &effective)
	_ = json.Unmarshal(v["real_user"], &real)
	if effective.ID != b.ID || real.ID != a.User.ID || string(v["impersonating"]) != "true" {
		t.Fatalf("identity flattened: %s", w.Body.String())
	}
	w = f.call(t, "POST", "/api/v1/auth/tokens", `{"label":"escape"}`, token)
	status(t, w, 403)
}

func TestPATLabelOneTimeSecretOwnerScopedRevokeAndSessionMintGuard(t *testing.T) {
	f := setup(t)
	token := root(t, f)
	w := f.call(t, "POST", "/api/v1/auth/tokens", `{"label":"  CI  "}`, token)
	status(t, w, 200)
	pat := secret(t, w)
	v := object(t, w)
	var info auth.APITokenInfo
	if e := json.Unmarshal(v["info"], &info); e != nil {
		t.Fatal(e)
	}
	if info.Label == nil || *info.Label != "CI" {
		t.Fatalf("label not trimmed: %+v", info)
	}
	w = f.call(t, "GET", "/api/v1/auth/tokens", "", token)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), pat) || strings.Contains(w.Body.String(), "token_hash") {
		t.Fatal("PAT list leaked credential")
	}
	u, e := f.users.Create(context.Background(), "other", "fixture-only:correct password", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	other, e := f.tokens.Issue(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "DELETE", "/api/v1/auth/tokens/"+info.ID, "", other)
	status(t, w, 404)
	w = f.call(t, "DELETE", "/api/v1/auth/tokens/"+info.ID, "", token)
	status(t, w, 204)
	w = f.call(t, "GET", "/api/v1/auth/me", "", pat)
	status(t, w, 401)
	f.seedSession(t, "owned-session", u.ID)
	managed, _, e := f.tokens.IssueSessionAPIToken(context.Background(), u.ID, "owned-session")
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "POST", "/api/v1/auth/tokens", `{}`, managed)
	status(t, w, 403)
}

func TestOwnPasswordErrorsDoNotSignOutAndSuccessfulChangeRevokesAll(t *testing.T) {
	f := setup(t)
	token := root(t, f)
	u, e := f.users.GetByUsername(context.Background(), "root")
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/users/" + u.User.ID
	w := f.call(t, "PATCH", path, `{"password":"new password"}`, token)
	status(t, w, 400)
	w = f.call(t, "PATCH", path, `{"password":"new password","current_password":"wrong"}`, token)
	status(t, w, 403)
	w = f.call(t, "GET", "/api/v1/auth/me", "", token)
	status(t, w, 200)
	w = f.call(t, "PATCH", path, `{"password":"new password","current_password":"correct password"}`, token)
	status(t, w, 200)
	_, e = f.tokens.Authenticate(context.Background(), token)
	if e == nil {
		t.Fatal("old login survived password change")
	}
}

func TestConstructorRejectsMissingSecurityDependencies(t *testing.T) {
	_, e := authhttp.New(authhttp.Options{})
	if e == nil {
		t.Fatal("unconfigured auth boundary must fail closed")
	}
	if errors.Is(e, context.Canceled) {
		t.Fatal("wrong initialization error")
	}
}

func (f *fixture) seedSession(t *testing.T, id, owner string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	e := f.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT OR IGNORE INTO workspaces(id,name,root_path,created_at) VALUES('authhttp-ws','Fixture','/tmp',?)`, now); e != nil {
			return e
		}
		_, e := tx.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES(?,'authhttp-ws','agent','shell','Fixture','running','/tmp',?,?,?)`, id, owner, now, now)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
}

func TestConcurrentOnboardingHasOneRootAndNoDuplicateSessionSuccess(t *testing.T) {
	f := setup(t)
	var wg sync.WaitGroup
	statuses := make(chan int, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest("POST", "/api/v1/onboarding/root", strings.NewReader(`{"password":"correct password"}`))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, r)
			statuses <- w.Code
		}()
	}
	wg.Wait()
	close(statuses)
	successes := 0
	for code := range statuses {
		switch code {
		case 200:
			successes++
		case 409:
		default:
			t.Fatalf("unexpected racing status %d", code)
		}
	}
	if successes != 1 {
		t.Fatalf("%d onboarding winners", successes)
	}
}

func TestJSONExtractionDistinguishesMediaSyntaxAndData(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		body, content string
		status        int
	}{
		{`{"password":"correct password"}`, "text/plain", 415},
		{`{"password":`, "application/json", 400},
		{`{}`, "application/json", 422},
		{`{"password":null}`, "application/json", 422},
		{`{"password":true}`, "application/json", 422},
		{`{"password":"correct password","password":"other password"}`, "application/json", 422},
	} {
		r := httptest.NewRequest("POST", "/api/v1/onboarding/root", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.content)
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		status(t, w, tc.status)
	}
}

func TestRootResetOtherAndDisableProtectsRoot(t *testing.T) {
	f := setup(t)
	token := root(t, f)
	w := f.call(t, "POST", "/api/v1/users", `{"username":"  other  ","password":"other password"}`, token)
	status(t, w, 200)
	var u identity.User
	if e := json.Unmarshal(w.Body.Bytes(), &u); e != nil {
		t.Fatal(e)
	}
	if u.Username != "other" || u.DisplayName != "  other  " || u.IsRoot {
		t.Fatalf("create normalization %+v", u)
	}
	other, e := f.tokens.Issue(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "PATCH", "/api/v1/users/"+u.ID, `{"password":"reset password"}`, token)
	status(t, w, 200)
	w = f.call(t, "GET", "/api/v1/auth/me", "", other)
	status(t, w, 401)
	record, e := f.users.GetByUsername(context.Background(), "root")
	if e != nil {
		t.Fatal(e)
	}
	w = f.call(t, "DELETE", "/api/v1/users/"+record.User.ID, "", token)
	status(t, w, 400)
	w = f.call(t, "PATCH", "/api/v1/users/"+record.User.ID, `{"disabled":true}`, token)
	status(t, w, 400)
	w = f.call(t, "DELETE", "/api/v1/users/"+u.ID, "", token)
	status(t, w, 204)
}

func TestSharedPolicyMayAdmitNonrootUsersAdminAndRefuseReadOnlyWrite(t *testing.T) {
	f := setupWith(t, func(o *authhttp.Options) {
		o.Authorize = func(r *http.Request, a auth.Context) error {
			if r.Method == "GET" && r.URL.Path == "/api/v1/users" {
				return nil
			}
			if a.ManagedSessionID != nil && r.Method != "GET" {
				return errors.New("fixture read-only policy refusal")
			}
			return nil
		}
	})
	_ = root(t, f)
	u, e := f.users.Create(context.Background(), "admin", "fixture-only:correct password", "Admin", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := f.tokens.Issue(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := f.call(t, "GET", "/api/v1/users", "", token)
	status(t, w, 200)
	w = f.call(t, "POST", "/api/v1/users", `{"username":"nope","password":"long password"}`, token)
	status(t, w, 403)
}

type mailRecorder struct {
	owner, recipient, otp string
	calls                 int
	err                   error
}

func (m *mailRecorder) SendOTP(_ context.Context, owner, recipient, otp string) error {
	m.owner, m.recipient, m.otp = owner, recipient, otp
	m.calls++
	return m.err
}
func (f *fixture) otpShare(t *testing.T) (string, string, string) {
	t.Helper()
	_ = root(t, f)
	u, e := f.users.GetByUsername(context.Background(), "root")
	if e != nil {
		t.Fatal(e)
	}
	f.seedSession(t, "shared-session", u.User.ID)
	token, otp, _, e := f.tokens.IssueShareOTPToken(context.Background(), u.User.ID, "shared-session", auth.Editor, 3600, nil, "locked@example.invalid")
	if e != nil {
		t.Fatal(e)
	}
	return token, otp, u.User.ID
}
func TestShareOTPIsPublicSingleUseAuditedAndPendingScopeCannotEscape(t *testing.T) {
	f := setup(t)
	token, otp, _ := f.otpShare(t)
	w := f.call(t, "GET", "/api/v1/share/whoami", "", token)
	status(t, w, 403)
	body, _ := json.Marshal(map[string]string{"token": token, "otp": otp})
	w = f.call(t, "POST", "/api/v1/share/verify", string(body), "")
	status(t, w, 200)
	w = f.call(t, "GET", "/api/v1/share/whoami", "", token)
	status(t, w, 200)
	v := object(t, w)
	if string(v["session_id"]) != `"shared-session"` || string(v["role"]) != `"editor"` {
		t.Fatal(w.Body.String())
	}
	w = f.call(t, "GET", "/api/v1/auth/me", "", token)
	status(t, w, 403)
	w = f.call(t, "POST", "/api/v1/share/verify", string(body), "")
	status(t, w, 401)
	if len(f.audits) != 2 || f.audits[0].Action != "share.verify" || f.audits[1].Action != "share.verify.fail" {
		t.Fatalf("share audit %+v", f.audits)
	}
}
func TestShareOTPPerShareBurnSurvivesPeerRotation(t *testing.T) {
	f := setup(t)
	token, otp, _ := f.otpShare(t)
	wrong := "000000"
	if wrong == otp {
		wrong = "999999"
	}
	for i := 1; i <= 5; i++ {
		body, _ := json.Marshal(map[string]string{"token": token, "otp": wrong})
		peer := netip.AddrPortFrom(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}), 1234).String()
		w := f.request(t, "POST", "/api/v1/share/verify", string(body), "", peer, "otto.example.invalid")
		status(t, w, 401)
		if i == 5 && string(object(t, w)["code"]) != `"otp_burned"` {
			t.Fatal(w.Body.String())
		}
	}
	body, _ := json.Marshal(map[string]string{"token": token, "otp": otp})
	w := f.call(t, "POST", "/api/v1/share/verify", string(body), "")
	status(t, w, 401)
}
func TestShareExtendKeepsLockedRecipientRefundsMailFailureAndRepends(t *testing.T) {
	mail := &mailRecorder{err: authhttp.DeliveryFailure("locked@example.invalid", errors.New("fixture SMTP failure"))}
	f := setupWith(t, func(o *authhttp.Options) { o.Mailer = mail })
	token, otp, owner := f.otpShare(t)
	body, _ := json.Marshal(map[string]string{"token": token, "email": "attacker@example.invalid"})
	// More than the hourly budget may fail delivery without consuming a slot.
	for i := 0; i < 4; i++ {
		w := f.call(t, "POST", "/api/v1/share/extend", string(body), "")
		status(t, w, 502)
	}
	if mail.calls != 4 || mail.owner != owner || mail.recipient != "locked@example.invalid" || mail.otp == "" {
		t.Fatalf("mail routing %+v", mail)
	}
	mail.err = nil
	for i := 0; i < 3; i++ {
		w := f.call(t, "POST", "/api/v1/share/extend", string(body), "")
		status(t, w, 200)
	}
	w := f.call(t, "POST", "/api/v1/share/extend", string(body), "")
	status(t, w, 429)
	if w.Header().Get("Retry-After") != "3600" {
		t.Fatal("extend budget retry mismatch")
	}
	verify, _ := json.Marshal(map[string]string{"token": token, "otp": mail.otp})
	w = f.call(t, "POST", "/api/v1/share/verify", string(verify), "")
	status(t, w, 200)
	w = f.call(t, "POST", "/api/v1/share/extend", string(body), "")
	status(t, w, 409)
	// Old code cannot replace the mailed fresh one (collision probability aside,
	// single-use verification already cleared even the current OTP).
	verify, _ = json.Marshal(map[string]string{"token": token, "otp": otp})
	w = f.call(t, "POST", "/api/v1/share/verify", string(verify), "")
	status(t, w, 401)
}

func TestProcessDefaultLoginBudgetSurvivesHandlerReplacement(t *testing.T) {
	f := setupWith(t, func(o *authhttp.Options) { o.Limits = nil })
	username := "global-fixture-" + time.Now().UTC().Format("150405.000000000")
	n := uint64(time.Now().UnixNano())
	peer := fmt.Sprintf("[%x:%x:%x:%x::1]:1234", n>>48, (n>>32)&65535, (n>>16)&65535, n&65535)
	body, _ := json.Marshal(map[string]string{"username": username, "password": "wrong"})
	for i := 0; i < 5; i++ {
		w := f.request(t, "POST", "/api/v1/auth/login", string(body), "", peer, "otto.example.invalid")
		want := 401
		if i == 4 {
			want = 429
		}
		status(t, w, want)
	}
	replacement, e := authhttp.New(f.options)
	if e != nil {
		t.Fatal(e)
	}
	f.h = replacement
	w := f.request(t, "POST", "/api/v1/auth/login", string(body), "", peer, "otto.example.invalid")
	status(t, w, 429)
	// The explicit isolated test boundary must not reuse the process default.
	options := f.options
	options.Limits = authhttp.NewLimits(time.Now)
	isolated, e := authhttp.New(options)
	if e != nil {
		t.Fatal(e)
	}
	f.h = isolated
	w = f.request(t, "POST", "/api/v1/auth/login", string(body), "", peer, "otto.example.invalid")
	status(t, w, 401)
}
