package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRootsEncodingAndExistingLaterCandidate(t *testing.T) {
	if EncodeCWD("/Users/dev/My repo_@+é") != "-Users-dev-My-repo----" {
		t.Fatal(EncodeCWD("/Users/dev/My repo_@+é"))
	}
	base := t.TempDir()
	first, second := filepath.Join(base, "a"), filepath.Join(base, "b")
	env := RootsEnv{Explicit: first + ":" + second}
	roots := env.Discover(filepath.Join(base, "fakehome"), base)
	if len(roots.Claude) != 1 || roots.Claude[0].Dir != first || len(roots.Codex) != 1 || roots.Codex[0].Dir != second {
		t.Fatal(roots)
	}
	roots.Claude = append(roots.Claude, Root{Dir: second, Label: "claude", Kind: RootExtra})
	target := filepath.Join(second, EncodeCWD("/repo"), "s.jsonl")
	os.MkdirAll(filepath.Dir(target), 0700)
	os.WriteFile(target, []byte("{}\n"), 0600)
	if got := roots.ClaudeSessionFile("/repo", "s"); got == nil || *got != target {
		t.Fatal(got)
	}
	if roots.ClaudeRootOf(filepath.Join(base, "b-sibling", "s.jsonl")) != nil {
		t.Fatal("lexical prefix escaped root")
	}
}
func TestRootsIsolationAccountPrecedenceAndPrivateDiscovery(t *testing.T) {
	base := t.TempDir()
	home, data := filepath.Join(base, "home"), filepath.Join(base, "data")
	os.MkdirAll(home, 0700)
	env := RootsEnv{Isolated: true}
	roots := env.Discover(home, data)
	if !reflect.DeepEqual(roots.AllDirs(), []string{filepath.Join(data, "e2e-transcripts", "claude"), filepath.Join(data, "e2e-transcripts", "codex")}) {
		t.Fatal(roots)
	}
	if got := env.ForSession(map[string]any{}, home, nil, nil); len(got.AllDirs()) != 0 {
		t.Fatal(got)
	}
	for _, dir := range []string{filepath.Join(home, ".claude-work", "projects"), filepath.Join(data, "provider-accounts", "account", "projects"), filepath.Join(data, "provider-accounts", "account", "sessions")} {
		os.MkdirAll(dir, 0700)
	}
	env = RootsEnv{CodexHome: stringValue(filepath.Join(base, "codex-custom"))}
	roots = env.Discover(home, data)
	if len(roots.Claude) != 4 || len(roots.Codex) != 2 || roots.Claude[1].Label != "claude-work" || roots.Claude[3].Kind != RootAccount {
		t.Fatal(roots)
	}
	accountRoot := filepath.Join(data, "provider-accounts")
	got := env.ForSession(map[string]any{"account_id": "account"}, home, &accountRoot, &data)
	if len(got.Claude) != 1 || got.Claude[0].Dir != filepath.Join(accountRoot, "account", "projects") {
		t.Fatal(got)
	}
	for _, id := range []string{"../bad", "", "x/y", ".", ".."} {
		if got := env.ForSession(map[string]any{"account_id": id}, home, &accountRoot, &data); len(got.AllDirs()) != 0 {
			t.Fatal(id, got)
		}
	}
	explicit := RootsEnv{Explicit: "/private/c:/private/x", Isolated: true}
	if got := explicit.Discover(home, data); got.Claude[0].Dir != "/private/c" {
		t.Fatal(got)
	}
}

func TestRootJoinsPreserveSymlinkParentTraversal(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	os.MkdirAll(filepath.Join(actual, "child"), 0700)
	link := filepath.Join(base, "link")
	if e := os.Symlink(filepath.Join(actual, "child"), link); e != nil {
		t.Fatal(e)
	}
	prefix := link + "/.."
	want := prefix + "/.claude/projects"
	if got := DefaultClaudeRoot(prefix); got != want {
		t.Fatalf("Rust join preserves OS traversal: got %q want %q", got, want)
	}
	codex := RootsEnv{CodexHome: &prefix}
	if got := codex.DefaultCodexRoot("unused"); got != prefix+"/sessions" {
		t.Fatal(got)
	}
	cwd, id := "/private/fixture-project", "synthetic-id"
	physical := filepath.Join(actual, ".claude", "projects", EncodeCWD(cwd), id+".jsonl")
	os.MkdirAll(filepath.Dir(physical), 0700)
	os.WriteFile(physical, []byte("{}\n"), 0600)
	roots := RootsEnv{}.ForSession(map[string]any{}, prefix, nil, nil)
	file := roots.ClaudeSessionFile(cwd, id)
	if file == nil || *file != want+"/"+EncodeCWD(cwd)+"/"+id+".jsonl" {
		t.Fatal(file)
	}
	if raw, e := os.ReadFile(*file); e != nil || string(raw) != "{}\n" {
		t.Fatal("join changed the resolved file", e)
	}
	accounts := prefix + "/accounts"
	account := RootsEnv{}.ForSession(map[string]any{"account_id": "acct"}, prefix, &accounts, nil)
	if account.Claude[0].Dir != accounts+"/acct/projects" {
		t.Fatal(account)
	}
	os.MkdirAll(filepath.Join(actual, ".claude-work", "projects"), 0700)
	data := prefix + "/data"
	physicalAccount := filepath.Join(actual, "data", "provider-accounts", "acct", "projects")
	os.MkdirAll(physicalAccount, 0700)
	discovered := RootsEnv{}.Discover(prefix, data)
	extra, acct := false, false
	for _, r := range discovered.Claude {
		if r.Dir == prefix+"/.claude-work/projects" {
			extra = true
		}
		if r.Dir == data+"/provider-accounts/acct/projects" {
			acct = true
		}
	}
	if !extra || !acct {
		t.Fatal(discovered)
	}
	isolated := RootsEnv{Isolated: true}.Discover(prefix, data)
	if isolated.Claude[0].Dir != data+"/e2e-transcripts/claude" {
		t.Fatal(isolated)
	}
	if !isDir(filepath.Join(actual, "data", "e2e-transcripts", "claude")) {
		t.Fatal("isolated root created under lexically cleaned ancestor")
	}
}

func TestClaudeRootOfUsesUnresolvedComponents(t *testing.T) {
	roots := TranscriptRoots{Claude: []Root{{Dir: "/a/link/..", Label: "raw"}, {Dir: "/a", Label: "fallback"}}}
	if got := roots.ClaudeRootOf("/a/file"); got == nil || got.Label != "fallback" {
		t.Fatal(got)
	}
	if got := roots.ClaudeRootOf("/a/link/../file"); got == nil || got.Label != "raw" {
		t.Fatal(got)
	}
	if got := (TranscriptRoots{Claude: []Root{{Dir: "./a"}}}).ClaudeRootOf("a/file"); got != nil {
		t.Fatal(got)
	}
}
