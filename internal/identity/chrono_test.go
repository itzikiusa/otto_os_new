package identity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestUserReadsPreserveSourceLeapTimestamp(t *testing.T) {
	r, s := testRepo(t)
	u, e := r.Create(context.Background(), "leap", "fixture", "Leap", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(context.Background(), "UPDATE users SET created_at=? WHERE id=?", "2016-07-08T03:05:60.300+00:00", u.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(got)
	if e != nil || !strings.Contains(string(b), `"created_at":"2016-07-08T03:05:60.300Z"`) {
		t.Fatal(string(b), e)
	}
	record, e := r.GetByUsername(context.Background(), "leap")
	if e != nil {
		t.Fatal(e)
	}
	b, e = json.Marshal(record.User)
	if e != nil || !strings.Contains(string(b), `:60.300Z`) {
		t.Fatal(string(b), e)
	}
	all, e := r.List(context.Background())
	if e != nil || len(all) != 1 {
		t.Fatal(all, e)
	}
}
func TestUserJSONUsesSourceAutoSI(t *testing.T) {
	r, s := testRepo(t)
	u, e := r.Create(context.Background(), "fraction", "fixture", "Fraction", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(context.Background(), "UPDATE users SET created_at=? WHERE id=?", "2026-01-02T03:04:05.1+00:00", u.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(context.Background(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(got)
	if e != nil || !strings.Contains(string(b), `:05.100Z`) {
		t.Fatal(string(b), e)
	}
}
