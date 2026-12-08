package repomap

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(content), 0600); e != nil {
		t.Fatal(e)
	}
}
func fixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "global-config"))
	t.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(home, "system-config"))
	// Keep the source tree outside the checkout even when the Go wrapper puts
	// t.TempDir below it. Ancestor ignore rules are real repo-map inputs, not
	// part of these isolated cache/parser fixtures. Own the parent as well:
	// parent-ignore tests write .ignore beside repo, never into shared /tmp.
	base, e := os.MkdirTemp("/tmp", "otto-repomap-fixture-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := os.RemoveAll(base); e != nil {
			t.Errorf("remove owned repository-map fixture: %v", e)
		}
	})
	root := filepath.Join(base, "repo")
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	return root
}
func generous() Options { o := DefaultOptions(); o.Budget = 5 * time.Second; return o }
func TestSourceDefaults(t *testing.T) {
	o := DefaultOptions()
	if o.MaxFiles != 400 || o.MaxFileBytes != 256*1024 || o.MaxLines != 100 || o.Budget != 400*time.Millisecond {
		t.Fatal(o)
	}
}
func TestRanksWidelyReferencedSymbolHighest(t *testing.T) {
	root := fixture(t)
	write(t, root, "core.rs", "pub fn shared_helper() -> i32 { 42 }\n")
	write(t, root, "a.rs", "fn a() { let _ = shared_helper(); }\n")
	write(t, root, "b.rs", "fn b() { let _ = shared_helper(); }\n")
	m, ok := Build(root, generous())
	if !ok || !strings.Contains(m, "shared_helper") || strings.Index(m, "core.rs") > strings.Index(m, "a.rs") {
		t.Fatal(m, ok)
	}
}
func TestUnicodeSignatureTruncationDoesNotPanic(t *testing.T) {
	defs, _, ok := extract("rs", "fn "+strings.Repeat("é", 59)+"() {}")
	if !ok || len(defs) != 1 || defs[0].signature != "fn "+strings.Repeat("é", 58)+"…" || !utf8.ValidString(defs[0].signature) {
		t.Fatal(defs, ok)
	}
}
func TestEmptyForNonCodeDirectory(t *testing.T) {
	root := fixture(t)
	write(t, root, "notes.txt", "just prose, no code\n")
	write(t, root, "data.json", `{"a":1}`)
	if m, ok := Build(root, generous()); ok || m != "" {
		t.Fatal(m, ok)
	}
	if _, ok := Build(filepath.Join(root, "missing"), generous()); ok {
		t.Fatal("missing root")
	}
}
func TestOutputRespectsLineBudget(t *testing.T) {
	root := fixture(t)
	for i := 0; i < 50; i++ {
		var lines []string
		for j := 0; j < 20; j++ {
			lines = append(lines, fmt.Sprintf("pub fn f_%d_%d() {}", i, j))
		}
		write(t, root, fmt.Sprintf("m%d.rs", i), strings.Join(lines, "\n"))
	}
	o := generous()
	o.MaxLines = 30
	m, ok := Build(root, o)
	if !ok || len(strings.Split(m, "\n")) > 30 {
		t.Fatal(m, ok)
	}
}
func TestAllSourceLanguageGrammarsAndDefinitionShapes(t *testing.T) {
	for _, tc := range []struct{ ext, source, want string }{
		{"rs", "pub struct Shape;\nimpl Shape { fn method(&self) {} }\nfn rust_fn() {}", "rust_fn"},
		{"ts", "export interface Shape {}\nexport type Alias = Shape;\nexport function tsFn() {}\nexport class TsClass {}", "tsFn"},
		{"tsx", "export function TsxFn() { return <div />; }", "TsxFn"},
		{"js", "function jsFn() {}\nclass JSClass { method() {} }", "jsFn"},
		{"jsx", "function JsxFn() { return <div />; }", "JsxFn"},
		{"mjs", "export function MjsFn() {}", "MjsFn"},
		{"cjs", "function CjsFn() {}", "CjsFn"},
		{"py", "def py_fn():\n    pass\nclass PyClass:\n    pass\n", "py_fn"},
		{"go", "package z\nfunc GoFn() {}\ntype GoType struct{}\n", "GoFn"},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			root := fixture(t)
			write(t, root, "source."+tc.ext, tc.source)
			m, ok := Build(root, generous())
			if !ok || !strings.Contains(m, tc.want) {
				t.Fatal(m, ok)
			}
		})
	}
}
func TestPageRankRetainsSourceDanglingMassPolicy(t *testing.T) {
	rank := pagerank(2, []map[int]float64{{1: 1}, {}})
	if len(rank) != 2 || math.Abs(rank[0]-.075) > 1e-12 || math.Abs(rank[1]-.13875) > 1e-12 {
		t.Fatal(rank)
	}
	if len(pagerank(0, nil)) != 0 {
		t.Fatal("nonempty empty graph")
	}
}
func TestRenderRanksDefinitionsAndCapsEightPerFile(t *testing.T) {
	var defs []definition
	for i := 0; i < 12; i++ {
		defs = append(defs, definition{name: fmt.Sprintf("f%d", i), line: i, signature: fmt.Sprintf("fn f%d() {}", i)})
	}
	files := []fileSymbols{{rel: "z.rs", defs: defs}, {rel: "a.rs", defs: []definition{{name: "a", line: 2, signature: "fn a() {}"}}}}
	m := render(files, []float64{1, 1}, map[string]int{"f11": 100}, 100)
	lines := strings.Split(m, "\n")
	if len(lines) != 11 || lines[0] != "a.rs:" || lines[2] != "z.rs:" || lines[3] != "  12: fn f11() {}" {
		t.Fatal(m)
	}
	if m := render(files, []float64{1, 1}, nil, 1); m != "a.rs:" {
		t.Fatal(m)
	}
}
func TestMaxFilesSizesBudgetAndUTF8(t *testing.T) {
	root := fixture(t)
	for i := 0; i < 4; i++ {
		write(t, root, fmt.Sprintf("file%d.rs", i), fmt.Sprintf("fn f%d() {}", i))
	}
	o := generous()
	o.MaxFiles = 1
	m, ok := Build(root, o)
	if !ok || strings.Count(m, ".rs:") != 1 {
		t.Fatal(m, ok)
	}
	o.MaxFiles = 0
	if _, ok = Build(root, o); ok {
		t.Fatal("zero file cap")
	}
	o = generous()
	o.MaxLines = 0
	if _, ok = Build(root, o); ok {
		t.Fatal("zero line cap")
	}
	o = generous()
	o.Budget = 0
	if _, ok = Build(root, o); ok {
		t.Fatal("zero budget")
	}
	write(t, root, "oversize.rs", "fn oversize() {}"+strings.Repeat(" ", 500))
	if e := os.WriteFile(filepath.Join(root, "invalid.rs"), []byte{0xff, 0xfe}, 0600); e != nil {
		t.Fatal(e)
	}
	o = generous()
	o.MaxFileBytes = 100
	m, ok = Build(root, o)
	if !ok || strings.Contains(m, "oversize") || strings.Contains(m, "invalid.rs") {
		t.Fatal(m, ok)
	}
}
func TestIgnoreLayersHiddenNegationAndNoSymlinks(t *testing.T) {
	root := fixture(t)
	write(t, root, ".git/HEAD", "fixture")
	write(t, root, ".gitignore", "git_ignored.rs\n!keep.rs\n")
	write(t, root, ".ignore", "keep.rs\nignore_ignored.rs\n!.shown.rs\n")
	write(t, root, ".git/info/exclude", "excluded.rs\n")
	for _, name := range []string{"visible.rs", "git_ignored.rs", "ignore_ignored.rs", "keep.rs", "excluded.rs", ".hidden.rs", ".shown.rs"} {
		write(t, root, name, "fn "+strings.TrimSuffix(strings.TrimPrefix(name, "."), ".rs")+"() {}")
	}
	outside := t.TempDir()
	write(t, outside, "outside.rs", "fn linked_secret() {}")
	if e := os.Symlink(filepath.Join(outside, "outside.rs"), filepath.Join(root, "link.rs")); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, filepath.Join(root, "linked-dir")); e != nil {
		t.Fatal(e)
	}
	m, ok := Build(root, generous())
	if !ok || !strings.Contains(m, "visible.rs") || !strings.Contains(m, ".shown.rs") {
		t.Fatal(m, ok)
	}
	for _, absent := range []string{"git_ignored.rs", "ignore_ignored.rs", "keep.rs", "excluded.rs", ".hidden.rs", "link.rs", "outside.rs"} {
		if strings.Contains(m, absent) {
			t.Fatal("filtered path leaked", absent, m)
		}
	}
}
func TestGitignoreNeedsRepositoryAndParentRulesApply(t *testing.T) {
	// Go1.27 testing.TempDir honors GOTMPDIR, which dev/go places inside this
	// checkout. This case needs system temp outside any enclosing repository.
	t.Setenv("GOTMPDIR", "")
	root := fixture(t)
	canonical, e := filepath.EvalSymlinks(root)
	if e != nil {
		t.Fatal(e)
	}
	for p := canonical; ; p = filepath.Dir(p) {
		if loadLayer(p).hasGit {
			t.Fatalf("fixture has enclosing repository: %s", p)
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	write(t, root, ".gitignore", "x.rs\n")
	write(t, root, "x.rs", "fn x() {}")
	if m, ok := Build(root, generous()); !ok || !strings.Contains(m, "x.rs") {
		t.Fatal("gitignore incorrectly applies outside repository", m)
	}
	write(t, filepath.Dir(root), ".ignore", "parent_ignored.rs\n")
	write(t, root, "parent_ignored.rs", "fn parent_ignored() {}")
	write(t, root, ".git/HEAD", "fixture")
	write(t, root, "kept.rs", "fn kept() {}")
	m, ok := Build(root, generous())
	if !ok || strings.Contains(m, "parent_ignored") || strings.Contains(m, "x.rs:") {
		t.Fatal(m, ok)
	}
}
func TestNestedIgnoreAndGitBoundaries(t *testing.T) {
	root := fixture(t)
	write(t, root, ".git/HEAD", "fixture")
	write(t, root, ".ignore", "sub/keep.rs\n")
	write(t, root, "sub/.gitignore", "!keep.rs\n*.rs\n!yes.rs\n")
	write(t, root, "sub/keep.rs", "fn keep() {}")
	write(t, root, "sub/no.rs", "fn no() {}")
	write(t, root, "sub/yes.rs", "fn yes() {}")
	write(t, root, ".gitignore", "inner/from_outer.rs\n")
	write(t, root, "inner/.git/HEAD", "inner")
	write(t, root, "inner/from_outer.rs", "fn inner() {}")
	m, ok := Build(root, generous())
	if !ok || !strings.Contains(m, "yes.rs") || !strings.Contains(m, "from_outer.rs") || strings.Contains(m, "keep.rs") || strings.Contains(m, "no.rs") {
		t.Fatal(m, ok)
	}
}
func TestGlobalExcludesAndHigherPriorityAllow(t *testing.T) {
	root := fixture(t)
	write(t, root, ".git/HEAD", "fixture")
	global := filepath.Join(t.TempDir(), "global-ignore")
	write(t, filepath.Dir(global), filepath.Base(global), "*.rs\n")
	configPath := os.Getenv("GIT_CONFIG_GLOBAL")
	write(t, filepath.Dir(configPath), filepath.Base(configPath), "[core]\nexcludesFile = "+global+"\n")
	write(t, root, ".gitignore", "!yes.rs\n")
	write(t, root, "yes.rs", "fn yes() {}")
	write(t, root, "no.rs", "fn no() {}")
	m, ok := Build(root, generous())
	if !ok || !strings.Contains(m, "yes.rs") || strings.Contains(m, "no.rs") {
		t.Fatal(m, ok)
	}
}
func TestCachePreservesSourceHEADAndOptionsSemantics(t *testing.T) {
	root := fixture(t)
	write(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	write(t, root, ".git/refs/heads/main", "one\n")
	write(t, root, "code.rs", "fn first() {}\n")
	m, ok := Cached(root, generous())
	if !ok {
		t.Fatal("no map")
	}
	write(t, root, "code.rs", "fn dirty_changed() {}\n")
	o := generous()
	o.MaxLines = 0
	if got, ok := Cached(root, o); !ok || got != m {
		t.Fatal("source dirty/options cache behavior changed", got, ok)
	}
	write(t, root, ".git/refs/heads/main", "two\n")
	got, ok := Cached(root, generous())
	if !ok || !strings.Contains(got, "dirty_changed") {
		t.Fatal(got, ok)
	}
	if sig, ok := repoSignature(root); !ok || sig != "two" {
		t.Fatal(sig, ok)
	}
	if e := os.Remove(filepath.Join(root, ".git/refs/heads/main")); e != nil {
		t.Fatal(e)
	}
	if sig, ok := repoSignature(root); !ok || sig != "refs/heads/main" {
		t.Fatal(sig, ok)
	}
	write(t, root, ".git/HEAD", "detached\n")
	if sig, ok := repoSignature(root); !ok || sig != "detached" {
		t.Fatal(sig, ok)
	}
}
func TestNoHEADMeansNoCacheAndContextCallback(t *testing.T) {
	root := fixture(t)
	write(t, root, "code.rs", "fn first() {}\n")
	m, ok := ForContext(root, 2)
	if !ok || len(strings.Split(m, "\n")) > 2 {
		t.Fatal(m, ok)
	}
	write(t, root, "code.rs", "fn changed() {}\n")
	got, ok := Cached(root, generous())
	if !ok || got == m || !strings.Contains(got, "changed") {
		t.Fatal(got, ok)
	}
}
func TestSourceGlobstarAlternatesEscapesAndBytePaths(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"file**.rs", "file_more.rs", true}, {"a/**/b/c.rs", "a/b/b/c.rs", true}, {"{one,two}.rs", "two.rs", true}, {"/root.rs", "sub/root.rs", false}, {"*.rs", "sub/code.rs", true}, {`\#literal.rs`, "#literal.rs", true}, {`trailing\ `, "trailing ", true}, {"[ab].rs", "b.rs", true}, {"[!ab].rs", "c.rs", true}, {"unclosed[.rs", "unclosed[.rs", true}, {"?.rs", "é.rs", false}, {"??.rs", "é.rs", true},
	} {
		p, ok := compileIgnore(tc.pattern)
		if !ok {
			t.Fatal("valid source pattern rejected", tc.pattern)
		}
		got := p.regex.MatchString(byteRunes(tc.path))
		if got != tc.want {
			t.Fatalf("%q matched %q=%v want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}
func TestCanonicalParentIgnoreAppliesThroughRootSymlink(t *testing.T) {
	real := fixture(t)
	write(t, filepath.Dir(real), ".ignore", "blocked.rs\n")
	write(t, real, "blocked.rs", "fn blocked() {}")
	write(t, real, "kept.rs", "fn kept() {}")
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(real, alias); e != nil {
		t.Fatal(e)
	}
	m, ok := Build(alias, generous())
	if !ok || !strings.Contains(m, "kept.rs") || strings.Contains(m, "blocked.rs") {
		t.Fatal(m, ok)
	}
}
func TestLossyPathMatchesRustUTF8ErrorGroups(t *testing.T) {
	for _, tc := range []struct{ bytes, want string }{{"a\xff\xff.rs", "a��.rs"}, {"a\xe2\x82.rs", "a�.rs"}, {"a\xe2\x82", "a�"}} {
		if got := lossyPath(tc.bytes); got != tc.want {
			t.Fatalf("%x => %q want %q", tc.bytes, got, tc.want)
		}
	}
}

func TestSourcePageRankFloatingBaseAndRelativeRootFile(t *testing.T) {
	// Rust evaluates this subtraction in f64, rather than an exact constant.
	damping := float64(.85)
	want := (1.0 - damping) / float64(3)
	got := pagerank(3, []map[int]float64{{}, {}, {}})
	for _, rank := range got {
		if rank != want {
			t.Fatalf("source dangling rank has different f64 base: got %.18g want %.18g", rank, want)
		}
	}
	root := t.TempDir()
	path := filepath.Join(root, "single.rs")
	if err := os.WriteFile(path, []byte("fn only() {}"), 0600); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(cwd, path)
	if err != nil {
		t.Fatal(err)
	}
	text, ok := Build(relative, DefaultOptions())
	if !ok || text != ":\n  1: fn only() {}" {
		t.Fatalf("source root-file strips complete root path: %q, %v", text, ok)
	}
}
