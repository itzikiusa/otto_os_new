package githttp

import (
	"encoding/json"
	"testing"
)

func TestNetworkHTTPRealPrivateBarePushFetchAndTarget(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	fixtureGit(t, f.root, "commit", "--allow-empty", "-m", "base")
	bare := t.TempDir()
	fixtureGit(t, bare, "init", "--bare")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	base := "/api/v1/repos/" + repo.ID
	if got := request(t, f, "POST", base+"/push", `{"branch":"main"}`, ""); got.Code != 200 {
		t.Fatalf("push=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "POST", base+"/fetch", "", ""); got.Code != 200 {
		t.Fatalf("fetch=%d %s", got.Code, got.Body.String())
	}
	target := request(t, f, "GET", base+"/push-target", "", "")
	if target.Code != 200 {
		t.Fatalf("target=%d %s", target.Code, target.Body.String())
	}
	var captured map[string]any
	if err := json.Unmarshal(target.Body.Bytes(), &captured); err != nil {
		t.Fatal(err)
	}
	if _, ok := captured["destination_hash"]; !ok {
		t.Fatal(captured)
	}
	if _, ok := captured["url"]; ok {
		t.Fatal("raw URL leaked")
	}
	if got := request(t, f, "POST", base+"/push", `{"force_with_lease":true}`, ""); got.Code != 409 {
		t.Fatalf("forceWithoutPin=%d %s", got.Code, got.Body.String())
	}
	if got := request(t, f, "POST", base+"/pull", `{"mode":"ff_only"}`, ""); got.Code != 200 {
		t.Fatalf("pull=%d %s", got.Code, got.Body.String())
	}
}
