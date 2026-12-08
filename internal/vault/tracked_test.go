package vault

import (
	"context"
	"os"
	"otto/internal/gitcmd"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceTrackedRecoveryUsesActualPrivateGitIndex(t *testing.T) {
	eng, root := engineFixture(t)
	ctx := context.Background()
	run := func(args ...string) {
		t.Helper()
		cmd := gitcmd.HardenedCommand(ctx, append([]string{"-C", root}, args...)...)
		gitcmd.TestHermetic(cmd)
		if raw, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(string(raw), e)
		}
	}
	run("init")
	for _, dir := range []string{".otto-history", ".trash"} {
		if e := os.Mkdir(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(root, dir, "fixture.txt"), []byte("owned fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	run("add", "--", ".otto-history", ".trash")
	v, e := eng.Register(ctx, "w", "Vault", &root, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = eng.Scan(ctx, v.ID); e != nil {
		t.Fatal(e)
	}
	st, e := eng.Status(ctx, "w", v.ID)
	if e != nil || !reflect.DeepEqual(st.TrackedRecovery, []string{".otto-history", ".trash"}) {
		t.Fatal(st, e)
	}
}
