package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func TestStashHTTPIdentityDropAndMissingSHADoesNotRemoveEntry(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	fixtureGit(t, f.root, "commit", "--allow-empty", "-m", "base")
	if err := os.WriteFile(filepath.Join(f.root, "new-file"), []byte("retain"), 0600); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/repos/" + repo.ID
	save := request(t, f, "POST", base+"/stash", `{"op":"save"}`, "")
	if save.Code != 200 {
		t.Fatalf("save=%d %s", save.Code, save.Body.String())
	}
	list := request(t, f, "GET", base+"/stashes", "", "")
	var rows []gitservice.StashInfo
	if err := json.Unmarshal(list.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("list=%s err=%v", list.Body.String(), err)
	}
	missing := request(t, f, "POST", base+"/stash", `{"op":"drop"}`, "")
	if missing.Code != 400 {
		t.Fatalf("missing=%d %s", missing.Code, missing.Body.String())
	}
	drop := request(t, f, "POST", base+"/stash", `{"op":"drop","sha":"`+rows[0].SHA+`"}`, "")
	if drop.Code != 200 {
		t.Fatalf("drop=%d %s", drop.Code, drop.Body.String())
	}
	list = request(t, f, "GET", base+"/stashes", "", "")
	if list.Body.String() != "[]" {
		t.Fatal(list.Body.String())
	}
}
