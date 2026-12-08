package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

func TestBuiltinProfileWire(t *testing.T) {
	worker := filepath.Join(t.TempDir(), "otto-plugin-ide")
	buildProfileWorker(t, worker)
	for _, language := range []string{"go", "cpp", "typescript", "javascript", "python", "rust", "java"} {
		if out, err := exec.Command(worker, "--local-editor-lsp-profile", language).Output(); err != nil || string(out) != "1\n" {
			t.Fatalf("profile %s returned %q, %v", language, out, err)
		}
	}
	if out, err := exec.Command(worker, "--local-editor-lsp-profile", "custom").Output(); err == nil || len(out) != 0 {
		t.Fatalf("custom profile returned %q, %v", out, err)
	}

	for _, lang := range []string{"typescript", "javascript"} {
		t.Run(lang, func(t *testing.T) {
			var file, source string
			if lang == "typescript" {
				file = "sample.ts"
				source = "class Shape { square(area: number): number { return area * area; } }\nconst total: number = new Shape().square(6);\nconst broken: number = 'wrong';\n"
			} else {
				file = "sample.js"
				source = "// @ts-check\nclass Shape {\n  /** @param {number} area */\n  square(area) { return area * area; }\n}\nconst total = new Shape().square(6);\n/** @type {number} */\nconst broken = 'wrong';\n"
			}
			root := fixtureRoot(t, map[string]string{file: source, "tsconfig.json": `{"compilerOptions":{"allowJs":true,"checkJs":true,"strict":true}}`})
			wire := startProfileWire(t, worker, lang, root, "OTTO_IDE_TEST_TYPESCRIPT", nil)
			wire.initialize(root, nil, false)
			tsSettings := map[string]any{
				"inlayHints":              map[string]any{"includeInlayParameterNameHints": "all"},
				"referencesCodeLens":      map[string]any{"enabled": true},
				"implementationsCodeLens": map[string]any{"enabled": true},
			}
			wire.settings = map[string]any{"typescript": tsSettings, "javascript": tsSettings}
			wire.send(map[string]any{"method": "workspace/didChangeConfiguration", "params": map[string]any{"settings": wire.settings}})
			doc := wire.open(root, file, lang, source)
			wire.diagnostics(doc, 2322, true)
			params := map[string]any{"textDocument": doc, "range": lspRange(0, 0, strings.Count(source, "\n"), 0)}
			if hints := wire.request("textDocument/inlayHint", params); !bytes.Contains(hints, []byte(`"value":"area"`)) || !bytes.Contains(hints, []byte(`"value":":"`)) {
				t.Fatalf("expected a parameter hint, got %s", hints)
			}
			var lenses []json.RawMessage
			if out := wire.request("textDocument/codeLens", map[string]any{"textDocument": doc}); json.Unmarshal(out, &lenses) != nil || len(lenses) == 0 {
				t.Fatalf("expected unresolved lenses, got %s", out)
			}
			found := false
			for _, lens := range lenses {
				if out := wire.request("codeLens/resolve", lens); bytes.Contains(out, []byte(`"1 reference"`)) && bytes.Contains(out, []byte(`"editor.action.showReferences"`)) && bytes.Contains(out, []byte(doc["uri"])) {
					found = true
					break
				}
			}
			if !found || wire.serverRequests["workspace/codeLens/refresh"] == 0 {
				t.Fatalf("missing an in-source resolved reference or an acknowledged CodeLens refresh: %v", wire.serverRequests)
			}
			wire.change(doc, 2, strings.Replace(source, "'wrong'", "42", 1))
			wire.diagnostics(doc, 2322, false)
			wire.shutdown("null")
		})
	}

	t.Run("python", func(t *testing.T) {
		source := "def square(area: int) -> int:\n    return area * area\n\ndef compute() -> int:\n    return square(6)\n\nbroken: int = 'wrong'\n"
		root := fixtureRoot(t, map[string]string{"sample.py": source, "pyrightconfig.json": `{"typeCheckingMode":"basic"}`})
		wire := startProfileWire(t, worker, "python", root, "OTTO_IDE_TEST_PYRIGHT", nil)
		wire.initialize(root, nil, false)
		doc := wire.open(root, "sample.py", "python", source)
		wire.diagnostics(doc, "reportAssignmentType", true)
		var items []json.RawMessage
		if out := wire.request("textDocument/prepareCallHierarchy", map[string]any{"textDocument": doc, "position": lspPosition(0, 6)}); json.Unmarshal(out, &items) != nil || len(items) != 1 {
			t.Fatalf("expected the Python call hierarchy item, got %s", out)
		}
		if out := wire.request("callHierarchy/incomingCalls", map[string]any{"item": items[0]}); !bytes.Contains(out, []byte(`"name":"compute"`)) {
			t.Fatalf("expected the actual caller in the Python source, got %s", out)
		}
		wire.change(doc, 2, strings.Replace(source, "'wrong'", "42", 1))
		wire.diagnostics(doc, "reportAssignmentType", false)
		wire.shutdown("null")
	})

	t.Run("java", func(t *testing.T) {
		source := "public class Sample {\n  static int square(int area) { return area * area; }\n  static int compute() { return square(6); }\n  int broken = \"wrong\";\n}\n"
		root := fixtureRoot(t, map[string]string{
			"src/Sample.java": source,
			".project":        `<projectDescription><name>otto-java-fixture</name><buildSpec><buildCommand><name>org.eclipse.jdt.core.javabuilder</name></buildCommand></buildSpec><natures><nature>org.eclipse.jdt.core.javanature</nature></natures></projectDescription>`,
			".classpath":      `<classpath><classpathentry kind="src" path="src"/><classpathentry kind="con" path="org.eclipse.jdt.launching.JRE_CONTAINER"/><classpathentry kind="output" path="bin"/></classpath>`,
		})
		wire := startProfileWire(t, worker, "java", root, "OTTO_IDE_TEST_JDTLS", []string{
			"OTTO_IDE_JDTLS_CACHE=" + t.TempDir(), "JDK_JAVA_OPTIONS=-Duser.home=" + t.TempDir(),
		})
		javaSettings := map[string]any{"java": map[string]any{"referencesCodeLens": map[string]bool{"enabled": true}, "implementationsCodeLens": map[string]bool{"enabled": true}}}
		wire.initialize(root, map[string]any{"settings": javaSettings}, false)
		wire.settings = javaSettings
		wire.send(map[string]any{"method": "workspace/didChangeConfiguration", "params": map[string]any{"settings": javaSettings}})
		doc := wire.open(root, "src/Sample.java", "java", source)
		wire.diagnostics(doc, 16777233, true)
		var items []json.RawMessage
		if out := wire.request("textDocument/prepareCallHierarchy", map[string]any{"textDocument": doc, "position": lspPosition(1, 14)}); json.Unmarshal(out, &items) != nil || len(items) != 1 {
			t.Fatalf("expected a Java call hierarchy item, got %s", out)
		}
		if out := wire.request("callHierarchy/incomingCalls", map[string]any{"item": items[0]}); !bytes.Contains(out, []byte(`"name":"compute()`)) {
			t.Fatalf("expected actual caller in Java source, got %s", out)
		}
		var lenses []json.RawMessage
		if out := wire.request("textDocument/codeLens", map[string]any{"textDocument": doc}); json.Unmarshal(out, &lenses) != nil || len(lenses) == 0 {
			t.Fatalf("expected JDTLS CodeLens entries, got %s", out)
		}
		found := false
		for _, lens := range lenses {
			if out := wire.request("codeLens/resolve", lens); bytes.Contains(out, []byte(`"1 reference"`)) || bytes.Contains(out, []byte(`"1 references"`)) {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("none of the Java lenses resolved to a source reference")
		}
		wire.change(doc, 2, strings.Replace(source, "\"wrong\"", "42", 1))
		wire.diagnostics(doc, 16777233, false)
		wire.shutdown("{}")
	})
}

func buildProfileWorker(t *testing.T, worker string) {
	t.Helper()
	if out, err := exec.Command("go", "build", "-p", "2", "-o", worker, ".").CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v\n%s", err, out)
	}
}

func fixtureRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, source := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

type wireMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type profileWire struct {
	t              *testing.T
	cmd            *exec.Cmd
	input          io.WriteCloser
	output         *bufio.Reader
	nextID         int
	notifications  []wireMessage
	settings       map[string]any
	serverRequests map[string]int
}

func startProfileWire(t *testing.T, worker, lang, root, envName string, extraEnv []string) *profileWire {
	t.Helper()
	tool := os.Getenv(envName)
	if tool == "" {
		t.Skipf("set %s for the real server fixture", envName)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 42*time.Second)
	t.Cleanup(cancel)
	home := t.TempDir()
	cmd := exec.CommandContext(ctx, worker, "--local-editor-lsp", lang, root, root, tool)
	cmd.Env = append([]string{
		"HOME=" + home, "XDG_CACHE_HOME=" + home, "PATH=" + filepath.Dir(tool) + ":/opt/homebrew/bin:/usr/bin:/bin",
	}, extraEnv...)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = input.Close()
		_ = stdout.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if t.Failed() && stderr.Len() != 0 {
			t.Logf("language server stderr: %s", stderr.String())
		}
	})
	return &profileWire{t: t, cmd: cmd, input: input, output: bufio.NewReader(stdout), serverRequests: map[string]int{}}
}

func (w *profileWire) send(payload map[string]any) {
	w.t.Helper()
	payload["jsonrpc"] = "2.0"
	body, err := json.Marshal(payload)
	if err == nil {
		err = locallsp.WriteMessage(w.input, body)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *profileWire) receive() wireMessage {
	w.t.Helper()
	body, err := locallsp.ReadMessage(w.output)
	if err != nil {
		w.t.Fatalf("read worker LSP stream: %v", err)
	}
	var msg wireMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		w.t.Fatal(err)
	}
	if msg.Method != "" && len(msg.ID) != 0 {
		w.serverRequests[msg.Method]++
		var result any
		if msg.Method == "workspace/configuration" {
			var params struct{ Items []struct{ Section string } }
			if err := json.Unmarshal(msg.Params, &params); err != nil {
				w.t.Fatal(err)
			}
			settings := make([]any, 0, len(params.Items))
			for _, item := range params.Items {
				settings = append(settings, w.settings[item.Section])
			}
			result = settings
		}
		w.send(map[string]any{"id": msg.ID, "result": result})
	}
	return msg
}

func (w *profileWire) request(method string, params any) json.RawMessage {
	w.t.Helper()
	w.nextID++
	id := fmt.Sprintf("editor-%d", w.nextID)
	w.send(map[string]any{"id": id, "method": method, "params": params})
	for {
		msg := w.receive()
		if msg.Method == "textDocument/publishDiagnostics" {
			w.notifications = append(w.notifications, msg)
		}
		if string(msg.ID) == strconv.Quote(id) {
			if len(msg.Error) != 0 {
				w.t.Fatalf("%s: %s", method, msg.Error)
			}
			return msg.Result
		}
	}
}

func (w *profileWire) initialize(root string, options any, rustReferences bool) json.RawMessage {
	w.t.Helper()
	caps := map[string]any{
		"workspace": map[string]any{"configuration": true, "workspaceFolders": true,
			"inlayHint": map[string]bool{"refreshSupport": true}, "codeLens": map[string]bool{"refreshSupport": true}},
		"textDocument": map[string]any{"publishDiagnostics": map[string]bool{"versionSupport": true}, "codeLens": map[string]any{}, "inlayHint": map[string]any{}},
	}
	if rustReferences {
		caps["experimental"] = map[string]any{"commands": map[string]any{"commands": []string{"rust-analyzer.showReferences"}}}
	}
	uri := fileURI(root)
	result := w.request("initialize", map[string]any{"processId": nil, "rootUri": uri, "workspaceFolders": []map[string]string{{"uri": uri, "name": "fixture"}},
		"capabilities": caps, "initializationOptions": options})
	w.send(map[string]any{"method": "initialized", "params": map[string]any{}})
	return result
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func (w *profileWire) open(root, file, lang, source string) map[string]string {
	uri := fileURI(filepath.Join(root, file))
	w.send(map[string]any{"method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri, "version": 1, "languageId": lang, "text": source},
	}})
	return map[string]string{"uri": uri}
}

func (w *profileWire) change(doc map[string]string, version int, source string) {
	w.send(map[string]any{"method": "textDocument/didChange", "params": map[string]any{
		"textDocument":   map[string]any{"uri": doc["uri"], "version": version},
		"contentChanges": []map[string]string{{"text": source}},
	}})
}

func (w *profileWire) diagnostics(doc map[string]string, code any, present bool) {
	w.t.Helper()
	encoded, err := json.Marshal(code)
	if err != nil {
		w.t.Fatal(err)
	}
	for {
		var msg wireMessage
		if len(w.notifications) > 0 {
			msg, w.notifications = w.notifications[0], w.notifications[1:]
		} else {
			msg = w.receive()
		}
		if msg.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var params struct {
			URI         string
			Diagnostics []struct{ Code json.RawMessage }
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			w.t.Fatal(err)
		}
		if params.URI != doc["uri"] {
			continue
		}
		found := false
		for _, diag := range params.Diagnostics {
			found = found || bytes.Equal(bytes.Trim(diag.Code, `"`), bytes.Trim(encoded, `"`))
		}
		if found == present {
			return
		}
	}
}

func (w *profileWire) shutdown(want string) {
	w.t.Helper()
	if out := w.request("shutdown", nil); string(out) != want {
		w.t.Fatalf("shutdown returned %s, want %s", out, want)
	}
	w.send(map[string]any{"method": "exit", "params": nil})
	_ = w.input.Close()
	if err := w.cmd.Wait(); err != nil {
		w.t.Fatal(err)
	}
}

func lspPosition(line, character int) map[string]int {
	return map[string]int{"line": line, "character": character}
}

func lspRange(startLine, startChar, endLine, endChar int) map[string]any {
	return map[string]any{"start": lspPosition(startLine, startChar), "end": lspPosition(endLine, endChar)}
}
