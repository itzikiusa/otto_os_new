package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-ide/internal/locallsp"
)

func TestLocalEditorLSPEntry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	worker := filepath.Join(t.TempDir(), "otto-plugin-ide")
	build := exec.CommandContext(ctx, "go", "build", "-p", "2", "-o", worker, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build IDE executable: %v\n%s", err, output)
	}
	probe := exec.CommandContext(ctx, worker, "--local-editor-lsp-protocol")
	if output, err := probe.Output(); err != nil || string(output) != "1\n" {
		t.Fatalf("LSP worker readiness probe = %q, error = %v", output, err)
	}

	t.Run("denies an out-of-project module before spawning a server", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, worker, "--local-editor-lsp", "go", t.TempDir(), t.TempDir(), worker)
		if output, err := cmd.Output(); err == nil || len(output) != 0 {
			t.Fatalf("unexpectedly admitted the out-of-project session: %q, %v", output, err)
		}
	})

	for _, tc := range []struct {
		lang, envName, file, source, want string
		files                             map[string]string
		line, character                   int
	}{
		{"go", "OTTO_IDE_TEST_GOPLS", "sample.go", "package fixture\n\nfunc target() int { return 42 }\nfunc greet() int { return target() }\n", "func target() int", map[string]string{"go.mod": "module fixture.local/cli\n\ngo 1.23.0\n"}, 3, 27},
		{"cpp", "OTTO_IDE_TEST_CLANGD", "sample.cpp", "int target() { return 42; }\nint use() { return target(); }\n", "int target()", nil, 1, 20},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			server := os.Getenv(tc.envName)
			if server == "" {
				t.Skipf("set %s for the real server fixture", tc.envName)
			}
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			cache := t.TempDir()
			for file, text := range tc.files {
				if err := os.WriteFile(filepath.Join(root, file), []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(root, tc.file)
			if err := os.WriteFile(path, []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, worker, "--local-editor-lsp", tc.lang, root, root, server)
			cmd.Env = []string{"PATH=" + filepath.Join(runtime.GOROOT(), "bin") + ":/usr/bin:/bin", "GOCACHE=" + cache, "GOMODCACHE=" + cache,
				"GOTELEMETRYDIR=" + filepath.Join(cache, "telemetry"), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off", "CGO_ENABLED=0"}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = stdin.Close()
				_ = stdout.Close()
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			reader := bufio.NewReader(stdout)
			request := func(raw string) {
				t.Helper()
				if err := locallsp.WriteMessage(stdin, []byte(raw)); err != nil {
					t.Fatal(err)
				}
			}
			result := func(id string) json.RawMessage {
				t.Helper()
				for {
					body, err := locallsp.ReadMessage(reader)
					if err != nil {
						t.Fatalf("read LSP reply: %v", err)
					}
					var reply struct {
						ID     json.RawMessage `json:"id"`
						Error  json.RawMessage `json:"error"`
						Result json.RawMessage `json:"result"`
					}
					if err := json.Unmarshal(body, &reply); err != nil {
						t.Fatal(err)
					}
					if string(reply.ID) == fmt.Sprintf("%q", id) {
						if len(reply.Error) != 0 {
							t.Fatalf("language server error: %s", reply.Error)
						}
						return reply.Result
					}
				}
			}
			request(fmt.Sprintf(`{"jsonrpc":"2.0","id":"initialize-from-editor","method":"initialize","params":{"rootUri":%q,"capabilities":{"textDocument":{"hover":{"contentFormat":["markdown"]}}}}}`, "file://"+root))
			if init := result("initialize-from-editor"); !bytes.Contains(init, []byte(`"hoverProvider":true`)) {
				t.Fatalf("real server did not advertise hover: %s", init)
			}
			request(`{"jsonrpc":"2.0","method":"initialized","params":{}}`)
			request(fmt.Sprintf(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{"textDocument":{"uri":%q,"languageId":%q,"version":1,"text":%q}}}`, "file://"+path, tc.lang, tc.source))
			request(fmt.Sprintf(`{"jsonrpc":"2.0","id":"hover-from-editor","method":"textDocument/hover","params":{"textDocument":{"uri":%q},"position":{"line":%d,"character":%d}}}`, "file://"+path, tc.line, tc.character))
			if hover := result("hover-from-editor"); !bytes.Contains(hover, []byte(tc.want)) {
				t.Fatalf("editor hover reply = %s, want %q", hover, tc.want)
			}
			request(`{"jsonrpc":"2.0","id":"shutdown-from-editor","method":"shutdown","params":null}`)
			if shutdown := result("shutdown-from-editor"); string(shutdown) != "null" {
				t.Fatalf("expected a graceful shutdown acknowledgment, got %s", shutdown)
			}
			request(`{"jsonrpc":"2.0","method":"exit","params":null}`)
			_ = stdin.Close()
			if err := cmd.Wait(); err != nil {
				t.Fatalf("server exit: %v", err)
			}
		})
	}
}
