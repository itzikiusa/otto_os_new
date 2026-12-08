package auth

import (
	"encoding/json"
	"otto/internal/rbac"
	"strings"
	"testing"
)

func TestRepositoryLeapSQLAndJSON(t *testing.T) {
	r, s, u, _ := fixture(t)
	raw, info, e := r.IssueAPIToken(bg, u, nil)
	if e != nil {
		t.Fatal(e)
	}
	exec(t, s, "UPDATE users SET created_at=? WHERE id=?", "2016-07-08T03:05:60.300+00:00", u)
	exec(t, s, "UPDATE auth_sessions SET created_at=?,last_seen_at=?,expires_at=? WHERE id=?", "2016-07-08T03:05:60.300+00:00", "2090-01-01T00:00:00+00:00", "2099-12-31T23:59:60.100+00:00", info.ID)
	c, e := r.Authenticate(bg, raw)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(c.RealUser)
	if e != nil || !strings.Contains(string(b), `:60.300Z`) {
		t.Fatal(string(b), e)
	}
	list, e := r.ListAPITokens(bg, u)
	if e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	b, e = json.Marshal(list[0])
	if e != nil || !strings.Contains(string(b), `"expires_at":"2099-12-31T23:59:60.100Z"`) {
		t.Fatal(string(b), e)
	}
	parsed, e := rbac.ParseTokenTimestamp("2099-12-31T23:59:60.100Z")
	if e != nil || !list[0].ExpiresAt.Equal(parsed) {
		t.Fatal(parsed, e)
	}
}
