package auth

import (
	"math"
	"otto/internal/chronotime"
	"otto/internal/rbac"
	"testing"
)

func TestImpersonationDeltaPersistsBeyondGoDuration(t *testing.T) {
	r, s, u, v := fixture(t)
	ttl, e := chronotime.DeltaDays(400 * 365)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ttl.ToDuration(); e == nil {
		t.Fatal("fixture must exceed GoDuration")
	}
	raw, e := r.IssueImpersonationTokenDelta(bg, u, v, ttl)
	if e != nil {
		t.Fatal(e)
	}
	var created, expires string
	if e = s.Reader.QueryRow("SELECT created_at,expires_at FROM auth_sessions WHERE token_hash=?", rbac.TokenHash(raw)).Scan(&created, &expires); e != nil {
		t.Fatal(e)
	}
	a, e := chronotime.ParseRFC3339(created)
	if e != nil {
		t.Fatal(e)
	}
	b, e := chronotime.ParseRFC3339(expires)
	if e != nil {
		t.Fatal(e)
	}
	if got := b.Sub(a); got != ttl {
		t.Fatal(got, ttl)
	}
	mustAuth(t, r, raw)
	past, e := r.IssueImpersonationTokenDelta(bg, u, v, ttl.Neg())
	if e != nil {
		t.Fatal(e)
	}
	denied(t, r, past)
}

// chrono's DateTime + TimeDelta operator panics at calendar overflow. Preserve
// that source boundary instead of wrapping nanoseconds into a live timestamp.
func TestImpersonationDeltaOverflowDoesNotPersist(t *testing.T) {
	r, s, u, v := fixture(t)
	max, e := chronotime.NewDelta(math.MaxInt64/1000, uint32(math.MaxInt64%1000)*1000000)
	if e != nil {
		t.Fatal(e)
	}
	var before int
	if e = s.Reader.QueryRow("SELECT COUNT(*) FROM auth_sessions").Scan(&before); e != nil {
		t.Fatal(e)
	}
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		_, _ = r.IssueImpersonationTokenDelta(bg, u, v, max)
	}()
	if !panicked {
		t.Fatal("source calendar overflow must not wrap")
	}
	var after int
	if e = s.Reader.QueryRow("SELECT COUNT(*) FROM auth_sessions").Scan(&after); e != nil || after != before {
		t.Fatal(before, after, e)
	}
	if _, e = chronotime.NewDelta(math.MaxInt64/1000, uint32(math.MaxInt64%1000)*1000000+1); e == nil {
		t.Fatal("duration above sourceMAX accepted")
	}
}
