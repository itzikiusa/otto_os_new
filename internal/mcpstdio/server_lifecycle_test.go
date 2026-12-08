package mcpstdio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"otto/internal/orderedjson"
)

type serverFailureReader struct{}

func (serverFailureReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

type serverFailureWriter struct {
	failure error
	short   bool
}

func (w serverFailureWriter) Write(p []byte) (int, error) {
	if w.short {
		return len(p) - 1, nil
	}
	return 0, w.failure
}

type serverFlushWriter struct{ bytes.Buffer }

func (*serverFlushWriter) Flush() error { return io.ErrClosedPipe }

func TestServerOwnedCleanupOnSourceIOAndProfileFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reader io.Reader
		writer io.Writer
		prefix string
	}{
		{"read", serverFailureReader{}, &bytes.Buffer{}, "read stdin: "},
		{"write", strings.NewReader(`{"id":1,"method":"ping"}`), serverFailureWriter{failure: io.ErrClosedPipe}, "write: "},
		{"short-write", strings.NewReader(`{"id":1,"method":"ping"}`), serverFailureWriter{short: true}, "write: "},
		{"flush", strings.NewReader(`{"id":1,"method":"ping"}`), &serverFlushWriter{}, "flush: "},
		{"utf8", bytes.NewReader([]byte{0xff, '\n'}), &bytes.Buffer{}, "read stdin: stream did not contain valid UTF-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options, closed := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture"})
			err := RunServer(context.Background(), tc.reader, tc.writer, options)
			if err == nil || !strings.HasPrefix(err.Error(), tc.prefix) {
				t.Fatalf("got %v", err)
			}
			if closed.Load() != 1 {
				t.Fatalf("cleanup=%d", closed.Load())
			}
		})
	}
	options, closed := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture", "OTTO_MCP_PROFILE": "bad.id"})
	if err := RunServer(context.Background(), strings.NewReader(""), &bytes.Buffer{}, options); err == nil {
		t.Fatal("invalid profile accepted")
	}
	if closed.Load() != 1 {
		t.Fatal("client construction precedes source profile validation and must release")
	}
}

func TestServerNoArtificialLineCap(t *testing.T) {
	options, _ := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture"})
	input := `{"id":1,"method":"ping","unused":"` + strings.Repeat("x", 8*1024*1024) + `"}`
	var output bytes.Buffer
	if err := RunServer(context.Background(), strings.NewReader(input), &output, options); err != nil {
		t.Fatal(err)
	}
	if got := len(stdioFrames(t, output.Bytes())); got != 1 {
		t.Fatalf("frames=%d", got)
	}
}

func TestServerFallbackLazinessAndIncompleteClientOwnership(t *testing.T) {
	options, closed := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture", "OTTO_MCP_BASE": " \n"})
	calls := 0
	options.FallbackBase = func() (string, error) { calls++; return "http://127.0.0.1:9", nil }
	if err := RunServer(context.Background(), strings.NewReader(""), &bytes.Buffer{}, options); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || closed.Load() != 1 {
		t.Fatal("source fallback or client lifecycle")
	}
	sentinel := errors.New("synthetic fallback unavailable")
	options.FallbackBase = func() (string, error) { return "", sentinel }
	if err := RunServer(context.Background(), strings.NewReader(""), &bytes.Buffer{}, options); !errors.Is(err, sentinel) {
		t.Fatalf("fallback error=%v", err)
	}
	if closed.Load() != 1 {
		t.Fatal("fallback failure must not construct another client")
	}
	options.FallbackBase = func() (string, error) { return "http://127.0.0.1:9", nil }
	for _, build := range []func(context.Context) (*http.Client, func(), error){
		func(context.Context) (*http.Client, func(), error) { return &http.Client{}, nil, nil },
		func(context.Context) (*http.Client, func(), error) { return nil, func() {}, nil },
	} {
		options.HTTPClient = build
		if err := RunServer(context.Background(), strings.NewReader(""), &bytes.Buffer{}, options); err == nil {
			t.Fatal("incomplete factory accepted")
		}
	}
}

func TestServerResolvedFilterSourceTypedDefaultsAndPositionalShape(t *testing.T) {
	c := serverContext{profiles: ptrString("database")}
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"profile":{"ids":["db"],"label":"DB","profiles":[{"id":"db","name":"DB","groups":["database"]}]}}`, true},
		{`{"profile":[["db"],"DB",[["db","DB",false,["database"],[],[]]]]}`, true},
		{`{"profile":{"ids":[],"label":"none","profiles":[]}}`, true},
		{`{"profile":{"ids":["db"],"profiles":[]}}`, false},
		{`{"profile":{"ids":["db"],"label":"DB","profiles":[{"id":"db","name":"DB","groups":null}]}}`, false},
		{`{"profile":{"ids":["db"],"label":"DB","profiles":[{"id":"db","name":"DB","all_tools":"yes"}]}}`, false},
	} {
		value, err := orderedjson.Decode([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		got := c.filterIn(value)
		if (got != nil) != tc.valid {
			t.Fatalf("synthetic filter %s got%v", tc.raw, got)
		}
		if got != nil && got.Label == "DB" && (!got.Allows("otto.query_db_readonly") || got.Allows("otto.create_pr")) {
			t.Fatal("actual shared profile policy changed")
		}
	}
}
