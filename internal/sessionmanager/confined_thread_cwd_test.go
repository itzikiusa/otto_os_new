package sessionmanager

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfinedThreadCWDUsesExistingHumanAgentPolicy(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	profile := filepath.Join(home, "owned-state")
	work := filepath.Join(home, "project")
	worktree := filepath.Join(root, "standalone-worktree")
	for _, path := range []string{home, profile, work, worktree} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(work, "profile-alias")
	if err := os.Symlink(profile, alias); err != nil {
		t.Fatal(err)
	}
	manager := Manager{options: Options{Home: home, DataDir: profile}}
	for _, tc := range []struct {
		name, workspace, cwd string
		allowed              bool
	}{
		{"project", work, work, true},
		{"human-selected worktree", work, worktree, true},
		{"filesystem root", work, "/", false},
		{"home parent", work, root, false},
		{"home without matching workspace", work, home, false},
		{"configured home workspace", home, home, true},
		{"owned state", work, profile, false},
		{"owned state through symlink", work, alias, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := manager.CheckConfinedAgentCWD(tc.workspace, tc.cwd)
			if (err == nil) != tc.allowed {
				t.Fatalf("directory admission: %v, want allowed=%t", err, tc.allowed)
			}
		})
	}
}
