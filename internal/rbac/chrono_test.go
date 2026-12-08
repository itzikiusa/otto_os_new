package rbac

import (
	"encoding/json"
	"testing"
)

func TestTokenLeapExpiryAndExactTouchThreshold(t *testing.T) {
	last, e := ParseTokenTimestamp("2016-07-08T03:05:60.300Z")
	if e != nil {
		t.Fatal(e)
	}
	at, e := ParseTokenTimestamp("2016-07-08T04:05:59.300Z")
	if e != nil {
		t.Fatal(e)
	}
	after, e := ParseTokenTimestamp("2016-07-08T04:05:59.300000001Z")
	if e != nil {
		t.Fatal(e)
	}
	expiry, e := ParseTokenTimestamp("2099-12-31T23:59:60Z")
	if e != nil {
		t.Fatal(e)
	}
	if TokenTouch("session", last, expiry, at).Touch {
		t.Fatal("source exact1h must not touch")
	}
	got := TokenTouch("session", last, expiry, after)
	if !got.Touch {
		t.Fatal("source1h+1ns must touch")
	}
	b, e := json.Marshal(got.ExpiresAt)
	if e != nil || string(b) != `"2016-08-07T04:05:59.300000001Z"` {
		t.Fatal(string(b), e)
	}
	if !TokenExpired(expiry, expiry) {
		t.Fatal("expiry equality")
	}
	before, e := ParseTokenTimestamp("2099-12-31T23:59:59.999999999Z")
	if e != nil || TokenExpired(expiry, before) {
		t.Fatal(e, "leap normalized early")
	}
}
