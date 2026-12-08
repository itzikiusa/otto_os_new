package githttp

import (
	"encoding/json"
	"otto/internal/gitservice"
	"testing"
)

// TestRepoReconnectRefreshesRemoteAndAccountLink verifies reconnecting an
// already-registered repo path refreshes its live origin remote and binds an
// explicitly selected saved account without creating a duplicate repo row.
func TestRepoReconnectRefreshesRemoteAndAccountLink(t *testing.T) {
	f := fixtureHTTP(t)
	repo := register(t, f)
	if repo.RemoteURL != nil || repo.GitAccountID != nil {
		t.Fatalf("expected initially unbound local repo: %+v", repo)
	}

	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/reconnected.git")
	acctResp := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Alice GH","username":"alice","token":"tok-rc"}`, "")
	var acct gitservice.Account
	if acctResp.Code != 200 || json.Unmarshal(acctResp.Body.Bytes(), &acct) != nil {
		t.Fatalf("create account: %d %s", acctResp.Code, acctResp.Body.String())
	}

	reconn := request(t, f, "POST", "/api/v1/workspaces/"+f.workspace+"/repos",
		`{"path":"`+f.root+`","git_account_id":"`+acct.ID+`"}`, "")
	if reconn.Code != 200 {
		t.Fatalf("reconnect repo: %d %s", reconn.Code, reconn.Body.String())
	}
	var updated gitservice.Repo
	if err := json.Unmarshal(reconn.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID != repo.ID || updated.RemoteURL == nil || *updated.RemoteURL != "https://github.com/acme/reconnected.git" || updated.GitAccountID == nil || *updated.GitAccountID != acct.ID {
		t.Fatalf("reconnect did not refresh remote/account on existing repo ID: %+v", updated)
	}
}
