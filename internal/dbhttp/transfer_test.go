package dbhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/dbdrivers/model"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserExportNativeRedisHeadersAndPreflight(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	prefix := "/connections/" + id + "/db/"
	response := call("alice", "POST", prefix+"export", `{"statement":"GET key","node":"kdb:3"}`)
	if response.Code != 200 || response.Header().Get("Content-Type") != "text/csv; charset=utf-8" || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Disposition") != `attachment; filename="export.csv"` || !strings.Contains(response.Body.String(), "db3 fixture@example.com") {
		t.Fatal(response.Code, response.Header(), response.Body.String())
	}
	response = call("alice", "POST", prefix+"export", `{"statement":"DEL key"}`)
	if response.Code != 403 || response.Header().Get("Content-Disposition") != "" {
		t.Fatal("write was not refused before response stream", response.Code, response.Body.String())
	}
}
func TestLocalExportHostRootGateAndActualFileResult(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	prefix := "/connections/" + id + "/db/"
	directory := t.TempDir()
	path := filepath.Join(directory, "nested", "result.json")
	raw := must(json.Marshal(map[string]any{"statement": "GET key", "local_path": path, "format": "json"}))
	response := call("alice", "POST", prefix+"export-to-path", string(raw))
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	if _, e := os.Stat(filepath.Dir(path)); !os.IsNotExist(e) {
		t.Fatal("non-root created directory", e)
	}
	response = call("root", "POST", prefix+"export-to-path", string(raw))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"done":true`) || response.Header().Get("Content-Type") != "application/x-ndjson; charset=utf-8" {
		t.Fatal(response.Code, response.Body.String())
	}
	if data := string(must(os.ReadFile(path))); !strings.Contains(data, "fixture@example.com") {
		t.Fatal(data)
	}
	response = call("root", "POST", prefix+"export-to-path", `{"statement":"GET key","local_path":"~someone/file"}`)
	if response.Code != 400 || !strings.Contains(response.Body.String(), "unsupported home path") {
		t.Fatal(response.Code, response.Body.String())
	}
}
func TestLocalImportKeepsRootPreflightAndStreamedEngineError(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	path := filepath.Join(t.TempDir(), "input.csv")
	ok(t, os.WriteFile(path, []byte("id\n1\n"), 0600))
	body := string(must(json.Marshal(map[string]any{"local_path": path, "format": "csv", "table": "events"})))
	response := call("alice", "POST", "/connections/"+id+"/db/import", body)
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("root", "POST", "/connections/"+id+"/db/import", body)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "file import is not supported for redis") {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestBrowserLateFailureAbortsInsteadOfSuccessfulPartialDownload(t *testing.T) {
	h, _, id, _ := redisHTTPFixture(t)
	request := httptest.NewRequest("POST", "/api/v1/connections/"+id+"/db/export", strings.NewReader(`{"statement":"GET fixture-fail"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Fixture-User", "alice")
	response := httptest.NewRecorder()
	var recovered any
	func() { defer func() { recovered = recover() }(); h.ServeHTTP(response, request) }()
	if recovered != http.ErrAbortHandler || response.Code != 200 {
		t.Fatal("late engine error was not an aborted stream", recovered, response.Code, response.Body.String())
	}
}

type cancelAtHeaders struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *cancelAtHeaders) WriteHeader(status int) {
	w.ResponseRecorder.WriteHeader(status)
	if status == 200 {
		w.cancel()
	}
}
func TestLocalExportFinishesOwnedFileAfterRequestDisconnect(t *testing.T) {
	h, service, id, _ := redisHTTPFixture(t)
	path := filepath.Join(t.TempDir(), "owned.json")
	body := string(must(json.Marshal(map[string]any{"statement": "GET fixture-delayed", "local_path": path, "format": "json"})))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest("POST", "/api/v1/connections/"+id+"/db/export-to-path", strings.NewReader(body)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Fixture-User", "root")
	response := &cancelAtHeaders{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
	h.ServeHTTP(response, request)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(path)
		history, e := service.ListHistory(context.Background(), id, 10)
		if e == nil && len(history) == 1 && strings.Contains(string(data), "fixture@example.com") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("client disconnect truncated local export")
}
func TestExportEnumUnitMapAndDirectoryExtensionSourceRules(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	response := call("alice", "POST", "/connections/"+id+"/db/export", `{"statement":"GET key","format":{"json":null}}`)
	if response.Code != 200 || response.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatal(response.Code, response.Body.String())
	}
	directory := t.TempDir()
	dest := must(resolveExportDestination(directory, model.NDJSON))
	if dest != filepath.Join(directory, "export.ndjson") {
		t.Fatal(dest)
	}
}

func TestBrowserExportUIFormatsMaxRowsAndMask(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	prefix := "/connections/" + id + "/db/"
	for _, tc := range []struct {
		name        string
		body        string
		contentType string
		disposition string
		contains    string
		absent      string
	}{
		{
			name:        "csv_with_names default UI format",
			body:        `{"statement":"GET key","format":"csv_with_names","max_rows":10}`,
			contentType: "text/csv; charset=utf-8",
			disposition: `attachment; filename="export.csv"`,
			contains:    "fixture@example.com",
		},
		{
			name:        "tsv",
			body:        `{"statement":"GET key","format":"tsv","max_rows":1}`,
			contentType: "text/tab-separated-values; charset=utf-8",
			disposition: `attachment; filename="export.tsv"`,
			contains:    "fixture@example.com",
		},
		{
			name:        "tsv_with_names",
			body:        `{"statement":"GET key","format":"tsv_with_names"}`,
			contentType: "text/tab-separated-values; charset=utf-8",
			disposition: `attachment; filename="export.tsv"`,
			contains:    "fixture@example.com",
		},
		{
			name:        "ndjson",
			body:        `{"statement":"GET key","format":"ndjson"}`,
			contentType: "application/x-ndjson; charset=utf-8",
			disposition: `attachment; filename="export.ndjson"`,
			contains:    `fixture@example.com`,
		},
		{
			name:        "csv preserved",
			body:        `{"statement":"GET key","format":"csv"}`,
			contentType: "text/csv; charset=utf-8",
			disposition: `attachment; filename="export.csv"`,
			contains:    "fixture@example.com",
		},
		{
			name:        "json preserved",
			body:        `{"statement":"GET key","format":"json"}`,
			contentType: "application/json; charset=utf-8",
			disposition: `attachment; filename="export.json"`,
			contains:    "fixture@example.com",
		},
		{
			name:        "masked browser export",
			body:        `{"statement":"GET key","format":"csv_with_names","mask":true,"max_rows":5}`,
			contentType: "text/csv; charset=utf-8",
			disposition: `attachment; filename="export.csv"`,
			contains:    "[redacted]",
			absent:      "fixture@example.com",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := call("alice", "POST", prefix+"export", tc.body)
			if response.Code != 200 {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if got := response.Header().Get("Content-Type"); got != tc.contentType {
				t.Fatalf("content-type=%q want=%q", got, tc.contentType)
			}
			if got := response.Header().Get("Content-Disposition"); got != tc.disposition {
				t.Fatalf("content-disposition=%q want=%q", got, tc.disposition)
			}
			body := response.Body.String()
			if tc.contains != "" && !strings.Contains(body, tc.contains) {
				t.Fatalf("expected %q in body %q", tc.contains, body)
			}
			if tc.absent != "" && strings.Contains(body, tc.absent) {
				t.Fatalf("did not expect %q in masked body %q", tc.absent, body)
			}
		})
	}
	if response := call("alice", "POST", prefix+"export", `{"statement":"GET key","format":"unknown_fmt"}`); response.Code != 422 {
		t.Fatalf("invalid format status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestLocalExportOverwriteMaskAndImportNode(t *testing.T) {
	_, _, id, call := redisHTTPFixture(t)
	prefix := "/connections/" + id + "/db/"
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing.csv")
	ok(t, os.WriteFile(existing, []byte("keep-me\n"), 0600))

	noOverwrite := must(json.Marshal(map[string]any{
		"statement":  "GET key",
		"local_path": existing,
		"format":     "csv_with_names",
		"overwrite":  false,
	}))
	response := call("root", "POST", prefix+"export-to-path", string(noOverwrite))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "file_exists:") {
		t.Fatalf("expected file_exists ndjson error: status=%d body=%s", response.Code, response.Body.String())
	}
	if got := string(must(os.ReadFile(existing))); got != "keep-me\n" {
		t.Fatalf("overwrite=false clobbered file: %q", got)
	}

	maskedPath := filepath.Join(dir, "masked.csv")
	maskedReq := must(json.Marshal(map[string]any{
		"statement":  "GET key",
		"local_path": maskedPath,
		"format":     "csv_with_names",
		"overwrite":  true,
		"mask":       true,
	}))
	response = call("root", "POST", prefix+"export-to-path", string(maskedReq))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"done":true`) {
		t.Fatalf("masked export-to-path failed: status=%d body=%s", response.Code, response.Body.String())
	}
	data := string(must(os.ReadFile(maskedPath)))
	if strings.Contains(data, "fixture@example.com") || !strings.Contains(data, "[redacted]") {
		t.Fatalf("masked export-to-path leaked PII: %q", data)
	}

	importFile := filepath.Join(dir, "input.csv")
	ok(t, os.WriteFile(importFile, []byte("id\n1\n"), 0600))
	importReq := must(json.Marshal(map[string]any{
		"local_path": importFile,
		"format":     "csv",
		"table":      "events",
		"node":       "kdb:3",
	}))
	response = call("root", "POST", prefix+"import", string(importReq))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "file import is not supported for redis") {
		t.Fatalf("import with node unexpected response: status=%d body=%s", response.Code, response.Body.String())
	}
}
