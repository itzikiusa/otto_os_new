package gitservice

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSubmoduleListingAndMovedGitlinkRemainVisible(t *testing.T) {
	t.Parallel()
	inner, innerRoot := fixture(t)
	writeFixture(t, innerRoot, "file", "inner\n")
	commitFixture(t, inner, "file")
	outer, root := fixture(t)
	fixtureGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", innerRoot, "sub")
	commitFixture(t, outer, ".gitmodules", "sub")
	modules, err := outer.Submodules(context.Background())
	if err != nil || len(modules) != 1 || modules[0].Path != "sub" || modules[0].URL == nil {
		t.Fatalf("modules=%+v %v", modules, err)
	}
	sub := filepath.Join(root, "sub")
	writeFixture(t, sub, "file", "changed\n")
	fixtureGit(t, sub, "add", "file")
	fixtureGit(t, sub, "commit", "-m", "moved")
	status, err := outer.Status(context.Background())
	if err != nil || len(status.Changes) != 1 || status.Changes[0].Path != "sub" {
		t.Fatalf("moved gitlink=%+v %v", status, err)
	}
}
