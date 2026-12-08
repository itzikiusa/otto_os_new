package githttp

import (
	"encoding/json"
	"otto/internal/gitservice"
	"testing"
)

func TestPeerAccountRotationDenialAndOwnerSecretSwapRecovery(t *testing.T) {
	f := fixtureHTTP(t)
	create := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Work GH","username":"alice","token":"synthetic-tok-v1"}`, "")
	var acct gitservice.Account
	if create.Code != 200 || json.Unmarshal(create.Body.Bytes(), &acct) != nil || acct.TokenRef == "" {
		t.Fatalf("create account failed: %d %s", create.Code, create.Body.String())
	}
	oldRef := acct.TokenRef

	// Peer cannot rotate owner's account
	if peer := request(t, f, "PATCH", "/api/v1/git/accounts/"+acct.ID, `{"token":"synthetic-hijack"}`, "other"); peer.Code != 403 {
		t.Fatalf("peer rotation must 403, got %d %s", peer.Code, peer.Body.String())
	}
	// Owner rotates token -> new TokenRef stored, old secret deleted, raw token never echoed
	rot := request(t, f, "PATCH", "/api/v1/git/accounts/"+acct.ID, `{"label":"Work GH Rotated","token":"synthetic-tok-v2"}`, "")
	var updated gitservice.Account
	if rot.Code != 200 || json.Unmarshal(rot.Body.Bytes(), &updated) != nil || updated.TokenRef == oldRef || updated.Label != "Work GH Rotated" {
		t.Fatalf("owner rotation failed: code=%d oldRef=%s updated=%+v", rot.Code, oldRef, updated)
	}
	if _, ok, err := f.secret.Get(oldRef); err != nil || ok {
		t.Fatalf("expected old secret ref %s to be deleted after rotation: ok=%v err=%v", oldRef, ok, err)
	}
	if got, ok, err := f.secret.Get(updated.TokenRef); err != nil || !ok || got != "synthetic-tok-v2" {
		t.Fatalf("expected new secret ref to hold rotated synthetic token: got=%q ok=%v err=%v", got, ok, err)
	}
}
