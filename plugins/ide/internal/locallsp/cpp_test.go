package locallsp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCppLaunchMatchesFrozenFlagsAndAuthorizedCompilationDatabase(t *testing.T) {
	root := t.TempDir()
	cmd, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "build"), 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "compile_commands.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "compile_commands.json"), filepath.Join(root, "compile_commands.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build", "compile_commands.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanCpp(LocalLease{ProjectRoot: root, ModuleRoot: root, Executable: cmd, Env: []string{"PATH=/fixture/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--background-index", "--clang-tidy", "--header-insertion=iwyu", "--completion-style=detailed", "--pch-storage=disk", "-j=4",
		"--compile-commands-dir=" + filepath.Join(plan.Root, "build")}
	if !reflect.DeepEqual(plan.Args, want) || !reflect.DeepEqual(plan.Env, []string{"PATH=/fixture/bin"}) {
		t.Fatalf("unexpected launch: %#v", plan)
	}
}

func TestCppLaunchRejectsCompilationDatabaseDirectoryAliasLeavingProject(t *testing.T) {
	project, external := t.TempDir(), t.TempDir()
	cmd, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(project, "approved.json")
	if err := os.WriteFile(inside, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inside, filepath.Join(external, "compile_commands.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(project, "build")); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanCpp(LocalLease{ProjectRoot: project, ModuleRoot: project, Executable: cmd})
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range plan.Args {
		if strings.HasPrefix(flag, "--compile-commands-dir=") {
			t.Fatalf("selected an out-of-project compilation directory: %s", flag)
		}
	}
}

func TestRealClangdEditorSession(t *testing.T) {
	clangd := os.Getenv("OTTO_IDE_TEST_CLANGD")
	if clangd == "" {
		t.Skip("set OTTO_IDE_TEST_CLANGD to the absolute installed clangd binary")
	}
	root := t.TempDir()
	path := filepath.Join(root, "sample.cpp")
	const source = "#if defined(OTTO_EDITOR_FIXTURE)\nint target() { return 42; }\n#endif\nint use() { /* 🧪 */ return target(); }\n"
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	commands, err := json.Marshal([]map[string]any{{
		"directory": root,
		"file":      path,
		"arguments": []string{"clang++", "-DOTTO_EDITOR_FIXTURE=1", "-c", path},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "build"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "build", "compile_commands.json"), commands, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := StartCpp(ctx, LocalLease{ProjectRoot: root, ModuleRoot: root, Executable: clangd, Env: []string{"PATH=/usr/bin:/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := client.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})
	if err := client.Open(ctx, path, 1, source); err != nil {
		t.Fatal(err)
	}
	atTarget := editorPosition(source, 3, "target()", 1)
	hover, err := client.Query(ctx, "textDocument/hover", path, atTarget)
	if err != nil || !bytes.Contains(hover, []byte("target")) || !bytes.Contains(hover, []byte("int")) {
		t.Fatalf("hover = %s, err = %v", hover, err)
	}
	definition, err := client.Query(ctx, "textDocument/definition", path, atTarget)
	var loc []struct {
		URI   string                   `json:"uri"`
		Range struct{ Start Position } `json:"range"`
	}
	if err != nil || json.Unmarshal(definition, &loc) != nil || len(loc) != 1 || !strings.HasSuffix(loc[0].URI, "/sample.cpp") || loc[0].Range.Start.Line != 1 {
		t.Fatalf("definition = %s, err = %v", definition, err)
	}
	changed := strings.Replace(source, "return target()", "return tar", 1)
	if err := client.Change(ctx, path, 2, changed); err != nil {
		t.Fatal(err)
	}
	completion, err := client.Query(ctx, "textDocument/completion", path, editorPosition(changed, 3, "tar", 3))
	if err != nil || !bytes.Contains(completion, []byte("target")) {
		t.Fatalf("unsaved completion = %s, err = %v", completion, err)
	}
	logEditorWire(t, root, hover, definition, completion)
}
