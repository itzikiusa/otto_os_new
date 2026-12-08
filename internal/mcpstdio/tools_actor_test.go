package mcpstdio

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/orderedjson"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func toolsActorOptions(t *testing.T, peer *httptest.Server) (Options, *atomic.Int32) {
	o, closed := serverOptions(t, map[string]string{"OTTO_MCP_TOKEN": "synthetic-session", "OTTO_MCP_BASE": peer.URL, "OTTO_SESSION_ID": "native-session", "OTTO_WORKSPACE_ID": "ws"})
	o.HTTPClient = func(ctx context.Context) (*http.Client, func(), error) {
		client, cleanup, err := newHTTPClient(ctx, func(string) (string, bool) { return "", false })
		if err != nil {
			return nil, nil, err
		}
		return client, func() { cleanup(); closed.Add(1) }, nil
	}
	return o, closed
}
func TestToolsActorActualTaskDropOtherRequestsAndOrdinaryOwnership(t *testing.T) {
	var audits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/git/repos/resolve":
			io.WriteString(w, `{"repo":{"id":"r"}}`)
		case "/api/v1/mcp/otto-tools/invoke":
			raw, _ := io.ReadAll(r.Body)
			if r.Method != http.MethodPost || string(raw) != `{"tool":"otto.get_usage_summary","arguments":{},"wait_seconds":15}` {
				t.Errorf("native canonical call changed: %s %s", r.Method, raw)
			}
			io.WriteString(w, `{"decision":"allowed","executed":true,"content":{"value":1}}`)
		case "/api/v1/mcp/tool-calls":
			audits.Add(1)
			w.WriteHeader(204)
		default:
			t.Error(r.URL)
			w.WriteHeader(500)
		}
	}))
	defer peer.Close()
	o, closed := toolsActorOptions(t, peer)
	input := `{"id":1,"method":"tools/call","params":{"name":"otto_comment_pr","arguments":[]}}` + "\n" + `{"id":2,"method":"ping"}` + "\n" + `{"id":3,"method":"tools/call","params":{"name":"otto_usage_summary"}}` + "\n" + `{"method":"tools/call","params":{"name":"otto_usage_summary"}}` + "\n"
	var output bytes.Buffer
	var interrupts atomic.Int32
	err := RunTools(context.Background(), ToolsIO{Reader: strings.NewReader(input), Writer: &output, InterruptRead: func() { interrupts.Add(1) }, InterruptWrite: func() { interrupts.Add(1) }}, o)
	if err != nil {
		t.Fatal(err)
	}
	frames := stdioFrames(t, output.Bytes())
	ids := map[string]bool{}
	for _, frame := range frames {
		raw, _ := orderedjson.Marshal(serverValue(frame, "id"))
		ids[string(raw)] = true
		if string(raw) == "3" {
			result := serverValue(frame, "result")
			failed, ok := serverValue(result, "isError").(bool)
			content, _ := serverValue(result, "content").([]any)
			if !ok || failed || len(content) != 1 {
				t.Fatal("ordinary request became a missing/error frame")
			}
			value := toolsValue(t, serverString(content[0], "text"))
			payload, _ := orderedjson.Marshal(value)
			if string(payload) != `{"value":1}` {
				t.Fatal("ordinary successful payload lost", string(payload))
			}
		}
	}
	if len(frames) != 2 || ids["1"] || !ids["2"] || !ids["3"] || audits.Load() != 1 || closed.Load() != 1 || interrupts.Load() != 0 {
		t.Fatalf("source drop/notification/ownership frames%d ids%v audits%d closes%d interrupts%d", len(frames), ids, audits.Load(), closed.Load(), interrupts.Load())
	}
}
func TestToolsActorActualParallelPingAndCancellationJoin(t *testing.T) {
	callStarted := make(chan struct{})
	callStopped := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" {
			t.Error("cancelled call bypassed canonical invoke or was unexpectedly audited")
			w.WriteHeader(500)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || string(raw) != `{"tool":"otto.get_usage_summary","arguments":{},"wait_seconds":15}` {
			t.Errorf("canonical call identity/arguments changed: %s %v", raw, err)
		}
		close(callStarted)
		<-r.Context().Done()
		close(callStopped)
	}))
	defer peer.Close()
	input, send := io.Pipe()
	output, receive := io.Pipe()
	defer input.Close()
	defer send.Close()
	defer output.Close()
	defer receive.Close()
	o, closed := toolsActorOptions(t, peer)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var readInterrupt, writeInterrupt atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- RunTools(ctx, ToolsIO{Reader: input, Writer: receive, InterruptRead: func() { readInterrupt.Add(1); input.Close() }, InterruptWrite: func() { writeInterrupt.Add(1); receive.Close() }}, o)
	}()
	io.WriteString(send, `{"id":1,"method":"tools/call","params":{"name":"otto_usage_summary"}}`+"\n")
	<-callStarted
	io.WriteString(send, `{"id":2,"method":"ping"}`+"\n")
	lines := bufio.NewReader(output)
	ping := make(chan string, 1)
	go func() { line, _ := lines.ReadString('\n'); ping <- line }()
	select {
	case line := <-ping:
		if !strings.Contains(line, `"id":2`) {
			t.Error(line)
		}
	case <-time.After(time.Second):
		t.Fatal("slow call blocked inline ping")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancellation returned success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("actor did not join cancelled IO/call")
	}
	select {
	case <-callStopped:
	case <-time.After(time.Second):
		t.Fatal("HTTP call not cancelled")
	}
	if closed.Load() != 1 || readInterrupt.Load() != 1 || writeInterrupt.Load() > 1 {
		t.Fatal("owned cancellation cleanup changed")
	}
}
func TestToolsActorSourceBoundedMalformedRecoveryAndProtocol(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("protocol-only frame called backend") }))
	defer peer.Close()
	o, _ := toolsActorOptions(t, peer)
	input := strings.Repeat("x", toolsMaxLineBytes+1) + "\n" + string([]byte{0xff, '\n'}) + "bad\n" + `{"id":null,"method":"initialize"}` + "\n" + `{"id":9,"method":"initialized"}` + "\n" + `{"id":4,"method":"ping"}`
	var output bytes.Buffer
	err := RunTools(context.Background(), ToolsIO{Reader: strings.NewReader(input), Writer: &output, InterruptRead: func() { t.Error("ordinary read interrupted") }, InterruptWrite: func() { t.Error("ordinary writer interrupted") }}, o)
	if err != nil {
		t.Fatal(err)
	}
	frames := stdioFrames(t, output.Bytes())
	if len(frames) != 5 {
		t.Fatalf("malformed recovery frames%d", len(frames))
	}
	caps := serverValue(serverValue(serverValue(frames[3], "result"), "capabilities"), "tools")
	if listed, _ := serverValue(caps, "listChanged").(bool); !listed {
		t.Fatal("source listChanged capability absent")
	}
}

func TestToolsActorActualEightCallBoundAndPermitRelease(t *testing.T) {
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	var active, maxActive atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp/tool-calls" {
			w.WriteHeader(204)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/mcp/otto-tools/invoke" || string(raw) != `{"tool":"otto.get_usage_summary","arguments":{},"wait_seconds":15}` {
			t.Errorf("unexpected accepted native call: %s %s %s", r.Method, r.URL, raw)
		}
		n := active.Add(1)
		defer active.Add(-1)
		for {
			old := maxActive.Load()
			if n <= old || maxActive.CompareAndSwap(old, n) {
				break
			}
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		io.WriteString(w, `{"decision":"allowed","executed":true,"content":{}}`)
	}))
	defer peer.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	o, _ := toolsActorOptions(t, peer)
	var input strings.Builder
	for i := 0; i < 9; i++ {
		fmt.Fprintf(&input, "{\"id\":%d,\"method\":\"tools/call\",\"params\":{\"name\":\"otto_usage_summary\"}}\n", i)
	}
	var output bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- RunTools(context.Background(), ToolsIO{Reader: strings.NewReader(input.String()), Writer: &output, InterruptRead: func() { t.Error("ordinary reader interrupted") }, InterruptWrite: func() { t.Error("ordinary writer interrupted") }}, o)
	}()
	for range 8 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("eight parallel calls did not start")
		}
	}
	select {
	case <-started:
		t.Fatal("ninth call bypassed source semaphore")
	case <-time.After(75 * time.Millisecond):
	}
	release <- struct{}{}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("finished call did not release its source permit")
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("completed calls were not joined")
	}
	for _, frame := range stdioFrames(t, output.Bytes()) {
		result := serverValue(frame, "result")
		failed, ok := serverValue(result, "isError").(bool)
		if result == nil || !ok || failed {
			t.Fatal("concurrency replies were errors or missing, not successful tool results")
		}
		content, _ := serverValue(result, "content").([]any)
		if len(content) != 1 {
			t.Fatal("successful reply content missing")
		}
		value := toolsValue(t, serverString(content[0], "text"))
		payload, _ := orderedjson.Marshal(value)
		if string(payload) != `{}` {
			t.Fatal("concurrency successful payload became nil or changed", string(payload))
		}
	}
	if maxActive.Load() != 8 || len(stdioFrames(t, output.Bytes())) != 9 {
		t.Fatal("source concurrency/replies differ")
	}
}
func TestToolsActorActualSourceSixSecondCallDrain(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	var audits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/mcp/tool-calls" {
			audits.Add(1)
			w.WriteHeader(204)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer peer.Close()
	o, closed := toolsActorOptions(t, peer)
	input := strings.NewReader("{\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"otto_usage_summary\"}}\n")
	var output bytes.Buffer
	before := time.Now()
	err := RunTools(context.Background(), ToolsIO{Reader: input, Writer: &output, InterruptRead: func() { t.Error("EOF reader interrupted") }, InterruptWrite: func() { t.Error("empty output writer interrupted") }}, o)
	elapsed := time.Since(before)
	if err != nil || elapsed < 5800*time.Millisecond || elapsed > 8*time.Second {
		t.Fatalf("source6s drain duration%s err%v", elapsed, err)
	}
	select {
	case <-started:
	default:
		t.Fatal("call never started")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("aborted call was not joined")
	}
	if output.Len() != 0 || audits.Load() != 0 || closed.Load() != 1 {
		t.Fatal("aborted call replied/audited or leaked client")
	}
}
func TestToolsActorActualSourceTwoSecondWriterDrain(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("ping issued HTTP") }))
	defer peer.Close()
	o, closed := toolsActorOptions(t, peer)
	output, writer := io.Pipe()
	defer output.Close()
	defer writer.Close()
	var interrupted atomic.Int32
	before := time.Now()
	err := RunTools(context.Background(), ToolsIO{Reader: strings.NewReader("{\"id\":1,\"method\":\"ping\"}\n"), Writer: writer, InterruptRead: func() { t.Error("EOF reader interrupted") }, InterruptWrite: func() { interrupted.Add(1); writer.Close() }}, o)
	elapsed := time.Since(before)
	if err != nil || elapsed < 1800*time.Millisecond || elapsed > 4*time.Second || interrupted.Load() != 1 || closed.Load() != 1 {
		t.Fatalf("source2s owned writer drain%s err%v interrupts%d", elapsed, err, interrupted.Load())
	}
}
func TestToolsActorExplicitIOOwnershipRequiredBeforeFactory(t *testing.T) {
	o, closed := serverOptions(t, map[string]string{"OTTO_MCP_TOKEN": "token"})
	err := RunTools(context.Background(), ToolsIO{Reader: strings.NewReader(""), Writer: io.Discard}, o)
	if err == nil || closed.Load() != 0 {
		t.Fatal("missing IO interrupt capabilities accepted")
	}
}

func TestToolsActorSourceWriteAllAndExactDiagnostics(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("ping issued HTTP") }))
	defer peer.Close()
	for _, fail := range []bool{false, true} {
		o, _ := toolsActorOptions(t, peer)
		var diagnostics bytes.Buffer
		o.Stderr = &diagnostics
		writer := &toolsFragmentWriter{fail: fail}
		err := RunTools(context.Background(), ToolsIO{Reader: strings.NewReader("{\"id\":1,\"method\":\"ping\"}\n"), Writer: writer, InterruptRead: func() { t.Error("ordinary read interrupted") }, InterruptWrite: func() { t.Error("completed writer interrupted") }}, o)
		if err != nil {
			t.Fatal(err)
		}
		if fail {
			if !strings.Contains(diagnostics.String(), "ottod mcp-tools: write stdout: synthetic writer failure") {
				t.Fatal("source writer diagnostic changed")
			}
		} else {
			if !strings.HasSuffix(writer.output.String(), "\n") || len(stdioFrames(t, writer.output.Bytes())) != 1 {
				t.Fatal("source write_all did not finish partial writes")
			}
		}
	}
}

type toolsFragmentWriter struct {
	output bytes.Buffer
	fail   bool
}

func (w *toolsFragmentWriter) Write(p []byte) (int, error) {
	if w.fail {
		return 0, fmt.Errorf("synthetic writer failure")
	}
	if len(p) > 3 {
		p = p[:3]
	}
	return w.output.Write(p)
}
