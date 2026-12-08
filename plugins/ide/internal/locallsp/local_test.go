package locallsp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestLanguageDetectionFollowsFrozenIDE(t *testing.T) {
	cases := map[string]string{
		"sample.GO": "go", "file:///sample.go?ignored": "go", "sample.go?kept": "",
		"jdt://contents/Thing.class": "java", "Makefile": "makefile", "dockerfile": "",
		"Dockerfile.dev": "dockerfile", "Something.csproj": "xml", "functions.ipynb": "notebook",
		"Containerfile": "", "README.mdx": "", "f.KT": "", "ssh://host/main.GO#mark": "go",
	}
	for path, want := range cases {
		if got := DetectLanguage(path); got != want {
			t.Errorf("DetectLanguage(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestGoLaunchUsesFrozenDefaultsAndRejectsOutOfScopeRoots(t *testing.T) {
	project := t.TempDir()
	module := filepath.Join(project, "sub")
	if err := os.Mkdir(module, 0700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	lease := GoLease{ProjectRoot: project, ModuleRoot: module, Executable: binary,
		Env: []string{"PATH=/fixture/bin", "GOGC=30"}, BuildTags: []string{"z,a a", "-bad", "unknown!", "linux"}}
	plan, err := PlanGo(lease)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Args) != 0 || filepath.Base(plan.Root) != "sub" || !reflect.DeepEqual(plan.Env, []string{"PATH=/fixture/bin", "GOGC=30", "GOMEMLIMIT=900MiB"}) {
		t.Fatalf("unexpected gopls launch: %#v", plan)
	}
	if !reflect.DeepEqual(plan.Settings.BuildFlags, []string{"-mod=mod", "-tags=a,linux,z"}) || !plan.Settings.SemanticTokens || plan.Settings.SymbolScope != "workspace" {
		t.Fatalf("unexpected gopls configuration: %#v", plan.Settings)
	}
	outside := t.TempDir()
	link := filepath.Join(project, "external")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{outside, link, "relative", filepath.Join(project, "missing")} {
		lease.ModuleRoot = root
		if _, err := PlanGo(lease); err == nil {
			t.Errorf("accepted unauthorized module root %q", root)
		}
	}
}

func TestRealGoplsEditorSession(t *testing.T) {
	gopls := os.Getenv("OTTO_IDE_TEST_GOPLS")
	if gopls == "" {
		t.Skip("set OTTO_IDE_TEST_GOPLS to the absolute cached gopls binary")
	}
	root, cache := t.TempDir(), t.TempDir()
	const source = "package fixture\n\nfunc greet() int { /* 🧪 */ return target() }\n"
	files := map[string]string{
		"go.mod":    "module fixture.local/editor\n\ngo 1.23.0\n",
		"sample.go": source,
		"tagged.go": "//go:build otto_ide_fixture\n\npackage fixture\n\nfunc target() int { return 42 }\n",
	}
	for file, body := range files {
		if err := os.WriteFile(filepath.Join(root, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lease := GoLease{ProjectRoot: root, ModuleRoot: root, Executable: gopls, BuildTags: []string{"otto_ide_fixture"},
		Env: []string{"PATH=" + filepath.Join(runtime.GOROOT(), "bin"), "GOCACHE=" + cache, "GOMODCACHE=" + cache,
			"GOTELEMETRYDIR=" + filepath.Join(cache, "telemetry"),
			"GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "CGO_ENABLED=0"}}
	if systemRoot := os.Getenv("SYSTEMROOT"); systemRoot != "" {
		lease.Env = append(lease.Env, "SYSTEMROOT="+systemRoot)
	}
	client, err := StartGo(ctx, lease)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := client.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(root, "sample.go")
	if err := client.Open(ctx, path, 1, source); err != nil {
		t.Fatal(err)
	}
	atTarget := editorPosition(source, 2, "target()", 1)
	hover, err := client.Query(ctx, "textDocument/hover", path, atTarget)
	if err != nil || !bytes.Contains(hover, []byte("func target() int")) {
		t.Fatalf("hover = %s, error = %v", hover, err)
	}
	definition, err := client.Query(ctx, "textDocument/definition", path, atTarget)
	if err != nil {
		t.Fatal(err)
	}
	var loc []struct {
		URI   string                   `json:"uri"`
		Range struct{ Start Position } `json:"range"`
	}
	if err := json.Unmarshal(definition, &loc); err != nil || len(loc) != 1 || !strings.HasSuffix(loc[0].URI, "/tagged.go") || loc[0].Range.Start.Line != 4 {
		t.Fatalf("definition = %s, error = %v", definition, err)
	}
	changed := strings.Replace(source, "return target()", "return tar", 1)
	if err := client.Change(ctx, path, 2, changed); err != nil {
		t.Fatal(err)
	}
	completion, err := client.Query(ctx, "textDocument/completion", path, editorPosition(changed, 2, "tar", 3))
	if err != nil || !bytes.Contains(completion, []byte(`"label":"target"`)) {
		t.Fatalf("completion on unsaved change = %s, error = %v", completion, err)
	}
	logEditorWire(t, root, hover, definition, completion)
}

func logEditorWire(t *testing.T, root string, hover, definition, completion json.RawMessage) {
	t.Helper()
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, response := range []struct {
		method string
		result json.RawMessage
	}{
		{"textDocument/hover", hover},
		{"textDocument/definition", definition},
		{"textDocument/completion", completion},
	} {
		result := strings.ReplaceAll(string(response.result), fileURI(canonical), "file:///fixture-root")
		result = strings.ReplaceAll(result, canonical, "/fixture-root")
		t.Logf(`wire {"method":%q,"result":%s}`, response.method, result)
	}
}

func editorPosition(source string, line int, token string, offset int) Position {
	text := strings.Split(source, "\n")[line]
	prefix := text[:strings.Index(text, token)]
	return Position{Line: uint32(line), Character: uint32(len(utf16.Encode([]rune(prefix))) + offset)}
}
