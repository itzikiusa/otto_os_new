package repodirectory

// This test is authored here but is coordinator-only: ordinary worker runs
// never execute Git. The selected binary is run only inside newly written
// private empty checkouts, using a private HOME and no network commands.
import (
	"context"
	"os"
	"otto/internal/core"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func writePrivateCheckout(t *testing.T, remote string) string {
	t.Helper()
	root := t.TempDir()
	for _, sub := range []string{"objects", "refs/heads"} {
		if e := os.MkdirAll(filepath.Join(root, ".git", sub), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for name, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "config": "[core]\nrepositoryformatversion = 0\nbare = false\n[remote \"origin\"]\nurl = " + remote + "\n[url \"https://canonical.invalid/\"]\ninsteadOf = https://alias.invalid/\n"} {
		if e := os.WriteFile(filepath.Join(root, ".git", name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.MkdirAll(filepath.Join(root, "src", "deep"), 0700); e != nil {
		t.Fatal(e)
	}
	return root
}
func TestCoordinatorReadOnlyCheckoutFallback(t *testing.T) {
	binary := os.Getenv("OTTO_REPODIRECTORY_GIT_TEST_BIN")
	if binary == "" {
		t.Skip("coordinator-only explicit Git binary required; no worker Git execution")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("select an explicit absolute Git binary")
	}
	info, e := os.Stat(binary)
	if e != nil || !info.Mode().IsRegular() {
		t.Fatal(info, e)
	}
	w := newWorld(t)
	ctx := context.Background()
	registered, e := gitservice.NewStore(w.s).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: w.wb.ID, Name: "rewritten", Path: writePrivateCheckout(t, "https://canonical.invalid/acme/app.git"), RemoteURL: ptr("https://canonical.invalid/acme/app.git")})
	if e != nil {
		t.Fatal(e)
	}
	clone := writePrivateCheckout(t, "https://alias.invalid/acme/app.git")
	home := t.TempDir()
	r, e := New(Options{Store: w.s, Sessions: w.r.sessions, Source: newTestGitRepoSource(w.s, gitservice.Options{GitBinary: binary, Environment: []string{"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}), LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}})
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(clone, "src", "deep")
	got, e := r.Resolve(ctx, credential(w.owner), &path, nil)
	if e != nil || got.Entry.Repo.ID != registered.ID || got.MatchedBy != ByRemote {
		t.Fatal(got, e)
	}
	got, e = r.ResolveIn(ctx, credential(w.owner), &CallerSession{CWD: path, WorkspaceID: w.wa.ID}, nil, nil)
	if e != nil || got.Entry.Repo.ID != registered.ID || got.MatchedBy != BySessionCWD {
		t.Fatal(got, e)
	}
	// Toplevel canonicalization can recover a registered checkout through a
	// symlinked parent. This returns Path, not Remote, even with another origin.
	alias := filepath.Join(t.TempDir(), "alias")
	if e = os.Symlink(registered.Path, alias); e != nil {
		t.Fatal(e)
	}
	path = filepath.Join(alias, "src", "deep")
	got, e = r.Resolve(ctx, credential(w.owner), &path, nil)
	if e != nil || got.Entry.Repo.ID != registered.ID || got.MatchedBy != ByPath {
		t.Fatal(got, e)
	}
	noCheckout := t.TempDir()
	_, e = r.Resolve(ctx, credential(w.owner), &noCheckout, nil)
	kind(t, e, core.NotFound)
}
