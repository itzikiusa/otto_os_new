package mcpstdio

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/orderedjson"
)

func serverOptions(t *testing.T, env map[string]string) (Options, *atomic.Int32) {
	t.Helper()
	closed := &atomic.Int32{}
	return Options{
		LookupEnv: func(key string) (string, bool) { v, ok := env[key]; return v, ok },
		ReadFile: func(string) ([]byte, error) {
			t.Error("external server must not read credential file")
			return nil, io.ErrUnexpectedEOF
		},
		FallbackBase: func() (string, error) { return "http://127.0.0.1:9", nil },
		Version:      "fixture-version",
		HTTPClient: func(context.Context) (*http.Client, func(), error) {
			return &http.Client{}, func() { closed.Add(1) }, nil
		},
		Stderr: io.Discard,
	}, closed
}

func stdioFrames(t *testing.T, output []byte) []*orderedjson.Object {
	t.Helper()
	var frames []*orderedjson.Object
	for _, line := range bytes.Split(bytes.TrimSpace(output), []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		value, err := orderedjson.Decode(line)
		if err != nil {
			t.Fatalf("invalid output frame: %v", err)
		}
		object, ok := value.(*orderedjson.Object)
		if !ok {
			t.Fatalf("output is %T", value)
		}
		frames = append(frames, object)
	}
	return frames
}
func objectField(t *testing.T, object *orderedjson.Object, key string) *orderedjson.Object {
	t.Helper()
	value, _ := object.Get(key)
	got, ok := value.(*orderedjson.Object)
	if !ok {
		t.Fatalf("%s is %T", key, value)
	}
	return got
}
func textField(t *testing.T, object *orderedjson.Object, key string) string {
	t.Helper()
	value, _ := object.Get(key)
	got, ok := value.(string)
	if !ok {
		t.Fatalf("%s is %T", key, value)
	}
	return got
}

// Source mcp_server.rs::notifications_are_never_answered_or_executed, plus
// actual framing and ownership around that source handler.
func TestServerNotificationsProtocolAndOwnedCleanup(t *testing.T) {
	options, closed := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture"})
	options.FallbackBase = func() (string, error) {
		t.Error("explicit base must avoid config fallback")
		return "", io.ErrUnexpectedEOF
	}
	lookup := options.LookupEnv
	options.LookupEnv = func(key string) (string, bool) {
		if key == "OTTO_MCP_BASE" {
			return "http://127.0.0.1:9", true
		}
		return lookup(key)
	}
	input := strings.Join([]string{
		`{"method":"tools/call","params":{"name":"otto.list_repos"}}`,
		`{"method":"ping"}`,
		`{"id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"id":2,"method":"notifications/initialized"}`,
		`{"id":null,"method":"ping"}`,
		`{"id":3,"method":"unknown"}`,
	}, "\n")
	var output bytes.Buffer
	if err := RunServer(context.Background(), strings.NewReader(input), &output, options); err != nil {
		t.Fatal(err)
	}
	if closed.Load() != 1 {
		t.Fatalf("owned cleanup count=%d", closed.Load())
	}
	frames := stdioFrames(t, output.Bytes())
	if len(frames) != 3 {
		t.Fatalf("frames=%d", len(frames))
	}
	result := objectField(t, frames[0], "result")
	if textField(t, result, "protocolVersion") != "2024-11-05" {
		t.Fatal("stdio source version changed")
	}
	info := objectField(t, result, "serverInfo")
	if textField(t, info, "name") != "otto" || textField(t, info, "version") != "fixture-version" {
		t.Fatal("server identity")
	}
	id, exists := frames[1].Get("id")
	if !exists || id != nil {
		t.Fatal("explicit null id must be answered")
	}
	failure := objectField(t, frames[2], "error")
	if textField(t, failure, "message") != "method not found: unknown" {
		t.Fatal("unknown method")
	}
}

func TestServerRequiredSourceTokenBeforeHTTP(t *testing.T) {
	options, closed := serverOptions(t, nil)
	options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		t.Error("missing token must not build HTTP client")
		return nil, nil, io.ErrUnexpectedEOF
	}
	var output bytes.Buffer
	err := RunServer(context.Background(), strings.NewReader(""), &output, options)
	want := "OTTO_API_TOKEN not set (mint a restricted MCP token in the MCP Control Plane → Otto Server tab)"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v", err)
	}
	if output.Len() != 0 || closed.Load() != 0 {
		t.Fatal("missing credential produced protocol or owned resource")
	}
}

func TestServerMalformedLineRecoveryAndScalarSourceDefault(t *testing.T) {
	options, _ := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture"})
	var output bytes.Buffer
	input := "{\n[]\n42\n{\"id\":8}\n{\"id\":9,\"method\":\"ping\"}"
	if err := RunServer(context.Background(), strings.NewReader(input), &output, options); err != nil {
		t.Fatal(err)
	}
	frames := stdioFrames(t, output.Bytes())
	if len(frames) != 3 {
		t.Fatalf("frames=%d", len(frames))
	}
	failure := objectField(t, frames[0], "error")
	if !strings.HasPrefix(textField(t, failure, "message"), "parse error: ") {
		t.Fatal("parse error absent")
	}
	failure = objectField(t, frames[1], "error")
	if textField(t, failure, "message") != "method not found: " {
		t.Fatal("source missing-method default changed")
	}
	_ = objectField(t, frames[2], "result")
}
