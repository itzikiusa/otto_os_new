package rbac

import (
	"encoding/hex"
	"otto/internal/chronotime"
	"strings"
	"testing"
	"time"
)

func TestTokenRandomnessAndHash(t *testing.T) {
	a, e := GenerateToken()
	if e != nil {
		t.Fatal(e)
	}
	b, e := GenerateToken()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := hex.DecodeString(a)
	if e != nil || len(raw) != 32 || a == b || a != strings.ToLower(a) {
		t.Fatal(a, b, e)
	}
	if TokenHash("abc") != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("sha256")
	}
}
func TestTokenLifetimeAndTouch(t *testing.T) {
	now := tokenChrono(t, time.Date(2026, 10, 23, 1, 2, 3, 0, time.UTC))
	exp := shiftTokenTime(t, now, time.Hour)
	for _, kind := range []string{"session", "api", "mcp", "agent_mcp", "impersonation", "share", "legacy"} {
		for _, age := range []time.Duration{time.Hour, time.Hour + time.Nanosecond} {
			got := TokenTouch(kind, shiftTokenTime(t, now, -age), exp, now)
			wantTouch := kind != "share" && age > time.Hour
			if got.Touch != wantTouch {
				t.Fatal(kind, age, got)
			}
			wantExp := exp
			if wantTouch && (kind == "session" || kind == "legacy") {
				wantExp = shiftTokenTime(t, now, 30*24*time.Hour)
			}
			if !got.ExpiresAt.Equal(wantExp) {
				t.Fatal(kind, got)
			}
		}
	}
	if !TokenExpired(exp, exp) || TokenExpired(exp, shiftTokenTime(t, exp, -time.Nanosecond)) {
		t.Fatal("expiry boundary")
	}
	if SessionTokenLifetime != 30*24*time.Hour || APITokenLifetime != 3650*24*time.Hour || ImpersonationTokenLifetime != 30*time.Minute {
		t.Fatal("lifetimes")
	}
}
func TestTokenTimestampOffsetAndErrors(t *testing.T) {
	v, e := ParseTokenTimestamp("2026-10-23T03:00:00.123456789+02:00")
	if e != nil || tokenGoTime(t, v).Location() != time.UTC || tokenGoTime(t, v).Hour() != 1 || v.Nanosecond() != 123456789 {
		t.Fatal(v, e)
	}
	if _, e = ParseTokenTimestamp("yesterday"); e == nil {
		t.Fatal("invalid timestamp")
	}
	if ClampShareTokenTTL(-1) != 60 || ClampShareTokenTTL(999999) != 86400 || ClampShareTokenTTL(3600) != 3600 {
		t.Fatal("clamp")
	}
}

func TestTokenTimestampChronoAcceptedSeparators(t *testing.T) {
	for _, s := range []string{"2026-10-23t03:00:00z", "2026-10-23 03:00:00Z"} {
		v, err := ParseTokenTimestamp(s)
		if err != nil || tokenGoTime(t, v).Hour() != 3 {
			t.Fatal(s, v, err)
		}
	}
}
func TestTokenTimestampRejectsGoOnlyExtensions(t *testing.T) {
	for _, s := range []string{"2026-10-23T3:00:00Z", "2026-10-23T03:00:00,1Z", "2026-10-23T03:00:00+24:00", "2026-10-23T03:00:00+02:60"} {
		if _, err := ParseTokenTimestamp(s); err == nil {
			t.Fatal(s)
		}
	}
}
func TestTokenTimestampChronoUnicodeMinus(t *testing.T) {
	v, err := ParseTokenTimestamp("2026-10-23T03:00:00−02:00")
	if err != nil || tokenGoTime(t, v).Hour() != 5 {
		t.Fatal(v, err)
	}
}

func tokenChrono(t *testing.T, v time.Time) chronotime.Time {
	t.Helper()
	out, e := chronotime.FromTime(v)
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func shiftTokenTime(t *testing.T, v chronotime.Time, d time.Duration) chronotime.Time {
	t.Helper()
	out, e := v.CheckedAdd(chronotime.DeltaFromDuration(d))
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func tokenGoTime(t *testing.T, v chronotime.Time) time.Time {
	t.Helper()
	out, e := v.ToTime()
	if e != nil {
		t.Fatal(e)
	}
	return out
}
