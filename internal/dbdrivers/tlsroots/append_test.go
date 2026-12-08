package tlsroots

import (
	"otto/internal/dbdrivers/testwire"
	"testing"
)

func TestAppendToPoolRejectsNilAndRetainsExistingAnchors(t *testing.T) {
	if e := AppendToPool(nil); e == nil {
		t.Fatal("nil pool accepted")
	}
	certs, e := mozillaCertificates()
	if e != nil {
		t.Fatal(e)
	}
	_, pool := testwire.Certificate(t, "private-os-anchor.test")
	before := pool.Subjects()
	if e = AppendToPool(pool); e != nil {
		t.Fatal(e)
	}
	if len(pool.Subjects()) != len(certs)+1 {
		t.Fatal("not every Mozilla anchor retained", len(pool.Subjects()), len(certs))
	}
	if string(pool.Subjects()[0]) != string(before[0]) {
		t.Fatal("existing pool entries replaced")
	}
	if e = AppendToPool(pool); e != nil || len(pool.Subjects()) != len(certs)+1 {
		t.Fatal("append not idempotent", e)
	}
}
