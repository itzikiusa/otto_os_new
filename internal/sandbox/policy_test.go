package sandbox

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixtureHome = "/nonexistent-otto-home/u"
const fixtureData = "/nonexistent-otto-test/Otto.v2"

func agent() Policy {
	return ForAgent("/work/project", fixtureHome, fixtureData, []string{fixtureData + "/provider-accounts/acct1"}, Full)
}
func at(t *testing.T, text, part string) int {
	t.Helper()
	n := strings.Index(text, part)
	if n < 0 {
		t.Fatalf("missing %q in profile:\n%s", part, text)
	}
	return n
}
func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		at(t, text, p)
	}
}

func TestSBPLDefaultDenyGlobalReadWriteRootsNetworkAndWrap(t *testing.T) {
	p := Policy{WritableRoots: []string{"/work", `/repo/quote"\x`}, DenyRead: []string{"/secret"}, Network: None}
	s := p.ToSBPL()
	contains(t, s, "(version 1)\n(deny default)", "(allow file-read*)", "(allow process-exec)", "(allow mach-lookup)\n", `(deny file-read* (subpath "/secret"))`, `(allow file-write* (subpath "/work"))`, `(subpath "/repo/quote\"\\x")`)
	if strings.Contains(s, "network-outbound") || strings.Contains(s, "(allow file-write*)\n") {
		t.Fatal(s)
	}
	p.Network = LoopbackOnly
	s = p.ToSBPL()
	contains(t, s, `(allow network-outbound (remote ip "localhost:*"))`, `(allow network-bind (local ip "localhost:*"))`)
	if strings.Contains(s, "(allow network-outbound)\n") {
		t.Fatal(s)
	}
	p.Network = Full
	contains(t, p.ToSBPL(), "(allow network-outbound)", "(allow network-inbound)", "(allow network-bind)")
	program, args := p.Wrap("claude", []string{"--foo", "bar"})
	if program != "/usr/bin/sandbox-exec" || !reflect.DeepEqual(args, []string{"-p", p.ToSBPL(), "claude", "--foo", "bar"}) {
		t.Fatal(program, args)
	}
	p.MachServices = []string{}
	if strings.Contains(p.ToSBPL(), "mach-lookup") {
		t.Fatal("empty allowlist became blanket")
	}
}

func TestAgentDataWorkAreasDesignAndAccountRuleOrder(t *testing.T) {
	p := agent()
	s := p.ToSBPL()
	deny := at(t, s, `(deny file-write* (subpath "`+fixtureData+`"))`)
	for _, area := range []string{"workflow-runs", "workflow-context", "scheduled", "personal", "goal-loops", "otto-runs", "swarm", "insights", "db_assist", "canvas", "browser_summarize"} {
		if at(t, s, `(subpath "`+fixtureData+"/"+area+`")`) < deny {
			t.Fatal(area)
		}
	}
	work := at(t, s, `(regex #"^/nonexistent-otto-test/Otto\.v2/design/[^/]+/work/")`)
	blobs := at(t, s, `(deny file-write* (subpath "`+fixtureData+`/design/blobs"))`)
	if !(deny < work && work < blobs) {
		t.Fatal("design carveout order")
	}
	acct := fixtureData + "/provider-accounts/acct1"
	all := at(t, s, `(subpath "`+fixtureData+`/provider-accounts"))`)
	own := at(t, s, `(allow file-read* (subpath "`+acct+`"))`)
	cfg := at(t, s, `(literal "`+acct+`/settings.json")`)
	if !(deny < all && all < own && own < cfg) {
		t.Fatal("account carveout order")
	}
	contains(t, s, `(prefix "`+fixtureData+`/otto.db")`, `(prefix "`+fixtureData+`/state.db")`, `(literal "`+fixtureData+`/secrets.json")`, `(subpath "`+fixtureData+`/logs")`, `(subpath "`+fixtureData+`/kube")`, `(subpath "`+fixtureData+`/tls")`)
	if deny < at(t, s, "(allow network-outbound)") {
		t.Fatal("trailing denies before network")
	}
	for _, root := range p.WritableRoots {
		if hasPrefix(root, fixtureData) {
			t.Fatal("in-data extra must be trailing reallow", root)
		}
	}
	if len(designWorkFilters(`/x"y`)) != 0 {
		t.Fatal("unembeddable regex granted")
	}
}

func TestAgentMachServicesAndCodeLoadingConfigDenials(t *testing.T) {
	s := agent().ToSBPL()
	contains(t, s, `(global-name "com.apple.trustd.agent")`, `(global-name "com.apple.SecurityServer")`, `(deny process-exec (literal "/bin/launchctl"))`)
	for _, bad := range []string{"(allow mach-lookup)\n", "com.apple.coreservices.launchservicesd", "com.apple.coreservices.appleevents", "com.apple.lsd.mapdb"} {
		if strings.Contains(s, bad) {
			t.Fatal(bad)
		}
	}
	top := at(t, s, `(regex #"^/nonexistent-otto-home/u/\.claude/[^/]+$")`)
	for _, rel := range []string{".claude.json", ".claude/settings.json", ".claude/settings.local.json", ".codex/config.toml", ".gemini/settings.json", ".claude/CLAUDE.md", ".codex/AGENTS.md", ".gemini/GEMINI.md"} {
		if at(t, s, `(literal "`+fixtureHome+"/"+rel+`")`) < top {
			t.Fatal(rel)
		}
	}
	for _, rel := range []string{".config/git", ".config/gh", ".claude/plugins", ".claude/hooks", ".claude/agents", ".claude/commands", ".claude/skills", ".claude/output-styles", ".codex/prompts", ".codex/skills", ".codex/packages", ".gemini/extensions", ".otto/context"} {
		if at(t, s, `(subpath "`+fixtureHome+"/"+rel+`")`) < top {
			t.Fatal(rel)
		}
	}
	contains(t, s, `(deny file-read* file-write* (subpath "`+fixtureHome+`/Library/WebKit/com.otto.app")`, `(subpath "`+fixtureHome+`/Library/Application Support/com.otto.app")`, `(subpath "`+fixtureHome+`/Library/Caches/com.otto.app")`, `(subpath "`+fixtureHome+`/Library/HTTPStorages/com.otto.app")`)
}

func TestAgentAllowsStateNotHomesSharedCachesOrScripts(t *testing.T) {
	p := agent()
	for _, rel := range []string{".claude", ".codex", ".gemini", ".otto", ".cache", ".npm", "Library/Caches", ".config", ".claude/skills", ".codex/packages"} {
		for _, r := range p.WritableRoots {
			if r == fixtureHome+"/"+rel {
				t.Fatal("blanket grant", rel)
			}
		}
	}
	for _, rel := range []string{".claude/projects", ".claude/todos", ".claude/statsig", ".codex/sessions", ".codex/tmp", ".gemini/antigravity-cli", ".config/configstore"} {
		contains(t, p.ToSBPL(), `(allow file-write* (subpath "`+fixtureHome+"/"+rel+`"))`)
	}
	s := p.ToSBPL()
	top := at(t, s, `(regex #"^/nonexistent-otto-home/u/\.codex/[^/]+$")`)
	scripts := at(t, s, `(regex #"^/nonexistent-otto-home/u/\.claude/[^/]+\.(sh|`)
	if scripts < top {
		t.Fatal("script deny before top-level grant")
	}
	env := AgentCacheEnv("/t/c")
	want := map[string]string{"npm_config_cache": "/t/c/npm", "UV_CACHE_DIR": "/t/c/uv", "PRE_COMMIT_HOME": "/t/c/pre-commit", "XDG_CACHE_HOME": "/t/c/xdg", "GOMODCACHE": "/t/c/go-mod", "CARGO_HOME": "/t/c/cargo", "GRADLE_USER_HOME": "/t/c/gradle", "MAVEN_ARGS": "-Dmaven.repo.local=/t/c/m2"}
	for _, v := range env {
		if expected, ok := want[v[0]]; ok && v[1] != expected {
			t.Fatalf("cache environment %s=%q want %q", v[0], v[1], expected)
		}
		delete(want, v[0])
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
}

func TestAgentGitDenialsFollowWorkAreaAndDeduplicate(t *testing.T) {
	data := t.TempDir()
	cwd := filepath.Join(data, "workflow-runs/r1")
	git := filepath.Join(cwd, ".git")
	if e := os.MkdirAll(git, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(git, "HEAD"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	s := ForAgent(cwd, fixtureHome, data, []string{git, git}, Full).ToSBPL()
	g := canonicalizeLenient(git)
	deny := at(t, s, `(deny file-write* (literal "`+g+`")`)
	reopen := at(t, s, `(subpath "`+canonicalizeLenient(data)+`/workflow-runs")`)
	if deny < reopen {
		t.Fatal("git reallowed after carveout")
	}
	for _, part := range []string{`(literal "` + g + `/config")`, `(literal "` + g + `/config.worktree")`, `(literal "` + g + `/commondir")`, `(subpath "` + g + `/hooks")`, `/(worktrees/[^/]+|modules/.+)/(config|config\.worktree|commondir)$`, `/worktrees/[^/]+/(gitdir)$`} {
		contains(t, s, part)
	}
	if strings.Count(s, `(literal "`+g+`/config")`) != 1 {
		t.Fatal("duplicate git deny")
	}
	for _, f := range []string{"objects", "refs", "index", "logs"} {
		if strings.Contains(s, `(literal "`+g+"/"+f+`")`) {
			t.Fatal("commit state denied", f)
		}
	}
}

func TestCanonicalizeLenientResolvesExistingAncestorsAndUnsafeCWD(t *testing.T) {
	tmp := t.TempDir()
	real := filepath.Join(tmp, "real")
	if e := os.Mkdir(real, 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(tmp, "link")
	if e := os.Symlink(real, link); e != nil {
		t.Fatal(e)
	}
	if got, want := canonicalizeLenient(filepath.Join(link, "hooks/x.sh")), filepath.Join(canonicalizeLenient(real), "hooks/x.sh"); got != want {
		t.Fatal(got, want)
	}
	for _, p := range []string{"/", "/nonexistent-otto-home", fixtureHome, fixtureData, fixtureData + "/bin", fixtureData + "/provider-accounts/a", fixtureData + "/design/blobs/work", fixtureData + "/design/A1/variants"} {
		if UnsafeSessionCWD(p, fixtureHome, fixtureData) == nil {
			t.Fatal("unsafe accepted", p)
		}
	}
	for _, p := range []string{"", "/outside/repo", "/nonexistent-otto-test", fixtureData + "/workflow-runs/r1", fixtureData + "/design/A1/work", fixtureHome + "/src/repo"} {
		if e := UnsafeSessionCWD(p, fixtureHome, fixtureData); e != nil {
			t.Fatal(p, *e)
		}
	}
	for _, cwd := range []string{"/", fixtureHome, "/nonexistent-otto-home"} {
		for _, root := range ForAgent(cwd, fixtureHome, fixtureData, []string{cwd}, Full).WritableRoots {
			if root == cwd {
				t.Fatal("broad writable root", root)
			}
		}
	}
}

func TestReadonlyAndProviderHomeHardeningAppendLast(t *testing.T) {
	p := agent().HardenReadOnly("/work/project", fixtureHome)
	s := p.ToSBPL()
	contains(t, s, `(literal "/work/project/.claude/settings.json")`, `(literal "/work/project/.mcp.json")`, `(subpath "/work/project/.claude/hooks")`, `(literal "/work/project/CLAUDE.md")`, `(literal "/work/project/AGENTS.md")`, `(literal "/work/project/GEMINI.md")`, `/\.claude/projects/[^/]+/memory(/|$)`)
	for _, rel := range []string{".ssh", ".aws", ".gnupg", ".config/gh", ".kube", ".netrc", ".git-credentials", ".docker/config.json", ".config/gcloud", ".azure"} {
		contains(t, s, `(subpath "`+fixtureHome+"/"+rel+`")`)
	}
	if strings.Contains(agent().ToSBPL(), fixtureHome+"/.ssh") {
		t.Fatal("ordinary reads restricted")
	}
	shadow := fixtureHome + "/.otto/context/codex/x/codex-home"
	s = agent().AllowProviderHome(shadow).ToSBPL()
	denied := at(t, s, `(subpath "`+fixtureHome+`/.otto/context")`)
	open := at(t, s, `(allow file-write* (subpath "`+shadow+`"))`)
	cfg := at(t, s, `(literal "`+shadow+`/config.toml")`)
	if !(denied < open && open < cfg) {
		t.Fatal("shadow ordering")
	}
	contains(t, s, `(subpath "`+shadow+`/skills")`, `(literal "`+shadow+`/AGENTS.md")`, `(subpath "`+shadow+`/prompts")`)
	if got := agent().AllowProviderHome("").ToSBPL(); got != agent().ToSBPL() {
		t.Fatal("empty home changed policy")
	}
}

func TestToolBlanketMachNoNetworkAndPrivateCacheSymlinks(t *testing.T) {
	p := ForTool("/tool/out")
	if p.Network != None || p.MachServices != nil || len(p.TrailingRules) != 0 {
		t.Fatal(p)
	}
	contains(t, p.ToSBPL(), "(allow mach-lookup)\n", `(subpath "/tool/out")`)
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	cargo := filepath.Join(home, ".cargo")
	gradle := filepath.Join(tmp, "gradle-home")
	cache := filepath.Join(tmp, "cache")
	for _, d := range []string{filepath.Join(cargo, "bin"), gradle} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	for path, body := range map[string]string{filepath.Join(cargo, "config.toml"): "[net]\n", filepath.Join(cargo, "credentials.toml"): "synthetic", filepath.Join(gradle, "gradle.properties"): "x=1"} {
		if e := os.WriteFile(path, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	lookup := func(k string) (string, bool) { return gradle, k == "GRADLE_USER_HOME" }
	SeedAgentCache(cache, home, lookup)
	SeedAgentCache(cache, home, lookup)
	for _, rel := range []string{"cargo/config.toml", "cargo/credentials.toml", "cargo/bin", "gradle/gradle.properties"} {
		fi, e := os.Lstat(filepath.Join(cache, rel))
		if e != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatal(rel, fi, e)
		}
	}
	if _, e := os.Lstat(filepath.Join(cache, "cargo/config")); !os.IsNotExist(e) {
		t.Fatal("missing config synthesized", e)
	}
}

func TestDecisionPreservesOptInLegacyExemptionsAndReadOnlyForceBoundary(t *testing.T) {
	for _, tc := range []struct {
		cfg            map[string]any
		kind, provider string
		want           *NetworkPolicy
	}{
		{nil, "agent", "claude", nil}, {map[string]any{"enabled": true}, "connection", "ssh", nil},
		{map[string]any{"enabled": true}, "agent", "custom", policyPtr(Full)},
		{map[string]any{"enabled": true, "network": "loopback"}, "agent", "claude", policyPtr(LoopbackOnly)},
		{map[string]any{"enabled": true, "network": "none"}, "agent", "shell", policyPtr(None)},
		{map[string]any{"enabled": true, "providers": []any{"claude"}}, "agent", "codex", nil},
		{map[string]any{"enabled": true, "providers": []any{"claude"}}, "agent", "custom", policyPtr(Full)},
		{map[string]any{"enabled": true, "exempt_providers": []any{"custom"}}, "agent", "custom", nil},
	} {
		if got := Decision(tc.cfg, tc.kind, tc.provider); !reflect.DeepEqual(got, tc.want) {
			t.Fatal(tc, got)
		}
	}
}
func policyPtr(p NetworkPolicy) *NetworkPolicy { return &p }

func TestSBPLPathLossyUTF8UsesRustInvalidSequenceBoundaries(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"/synthetic/\xff\xff", "/synthetic/��"},
		{"/synthetic/\xe2\x82", "/synthetic/�"},
		{"/synthetic/\xed\xa0\x80", "/synthetic/���"},
	} {
		if got := filter("literal", tc.raw); got != `(literal "`+tc.want+`")` {
			t.Fatalf("path encoding %x: %q want %q", tc.raw, got, tc.want)
		}
	}
	for _, pair := range AgentCacheEnv("/synthetic/\xff\xff") {
		if strings.Contains(pair[1], "\xff") || !strings.Contains(pair[1], "/synthetic/��/") {
			t.Fatalf("cache env must use source lossy display: %q", pair)
		}
	}
}

func TestCanonicalizeMissingLeafPreservesSymlinkDotDotFilesystemSemantics(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	deep := filepath.Join(real, "deep")
	if e := os.MkdirAll(deep, 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(root, "link")
	if e := os.Symlink(deep, link); e != nil {
		t.Fatal(e)
	}
	raw := link + "/../missing"
	want := canonicalizeLenient(real) + "/missing"
	if got := canonicalizeLenient(raw); got != want {
		t.Fatalf("symlink/.. lost physical parent: got %s want %s", got, want)
	}
}

func TestUnresolvedPathPrefixPreservesParentComponentsLikeRust(t *testing.T) {
	if hasPrefix("/missing/a/../b", "/missing/b") {
		t.Fatal("unresolved parent components were lexically collapsed")
	}
	if !hasPrefix("/missing/a/../b", "/missing/a") {
		t.Fatal("source raw component prefix lost")
	}
	if got := UnsafeSessionCWD(fixtureData+"/workflow-runs/../bin", fixtureHome, fixtureData); got != nil {
		t.Fatal("source strip_prefix must retain unresolved tail components", *got)
	}
}

func TestCanonicalizeMissingRelativeAncestorsRetainsSourceRelativePath(t *testing.T) {
	path := "nonexistent-otto-sandbox-relative-" + t.Name() + "/child"
	if got := canonicalizeLenient(path); got != path {
		t.Fatalf("source fallback is relative: got %q want %q", got, path)
	}
}
