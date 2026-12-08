//go:build darwin || linux

package codexapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests launch a real subprocess with real stdin/stdout/stderr pipes.
// The helper is only a deterministic protocol peer; passing is not acceptance
// against the installed Codex app-server and does not enable a provider.
func TestCodexAppServerProcessHelper(t *testing.T) {
	if os.Getenv("OTTO_CODEXAPP_TEST_HELPER") != "1" {
		return
	}
	if err := runCodexAppServerProcessHelper(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(71)
	}
	os.Exit(0)
}

type peerMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func runCodexAppServerProcessHelper() error {
	if path := os.Getenv("OTTO_CODEXAPP_TEST_PID_FILE"); path != "" {
		if err := os.WriteFile(path, []byte(fmt.Sprint(os.Getpid())), 0600); err != nil {
			return err
		}
	}
	scenario := os.Getenv("OTTO_CODEXAPP_TEST_SCENARIO")
	r := bufio.NewReader(os.Stdin)
	read := func() (peerMessage, error) {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return peerMessage{}, err
		}
		var m peerMessage
		err = json.Unmarshal(line, &m)
		return m, err
	}
	send := func(value any) error { return json.NewEncoder(os.Stdout).Encode(value) }
	first, err := read()
	if err != nil {
		return err
	}
	if first.Method != "initialize" || len(first.ID) == 0 {
		return fmt.Errorf("first message is not initialize request: %s", first.Method)
	}
	var init struct {
		ClientInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(first.Params, &init); err != nil {
		return err
	}
	if init.ClientInfo.Name != "otto-test" || init.ClientInfo.Version != "0-test" {
		return fmt.Errorf("missing declared client identity")
	}
	switch scenario {
	case "stall-initialize":
		_, err := io.Copy(io.Discard, r)
		return err
	case "malformed-initialize":
		_, err := io.WriteString(os.Stdout, "{not-json}\n")
		return err
	case "truncated-initialize":
		_, err := io.WriteString(os.Stdout, `{"id":`)
		return err
	case "reject-initialize":
		return send(map[string]any{"id": first.ID, "error": map[string]any{"code": -32600, "message": "unsupported initialize"}})
	}
	// Stderr must never enter the JSON protocol decoder, even if it contains
	// a line that would be a valid but hostile RPC response on stdout.
	fmt.Fprintln(os.Stderr, `{"id":0,"result":{"wrong_stream":true}}`)
	response, _ := json.Marshal(map[string]any{"id": first.ID, "result": map[string]any{"userAgent": "codex-fixture"}})
	for _, b := range append(response, '\n') {
		if _, err := os.Stdout.Write([]byte{b}); err != nil {
			return err
		}
	}
	second, err := read()
	if err != nil {
		return err
	}
	if second.Method != "initialized" || len(second.ID) != 0 {
		return fmt.Errorf("initialize was not followed by initialized notification")
	}
	if scenario == "reverse-replies" {
		a, err := read()
		if err != nil {
			return err
		}
		b, err := read()
		if err != nil {
			return err
		}
		if err := send(map[string]any{"id": b.ID, "result": json.RawMessage(b.Params)}); err != nil {
			return err
		}
		if err := send(map[string]any{"id": a.ID, "result": json.RawMessage(a.Params)}); err != nil {
			return err
		}
	}
	for {
		m, err := read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch m.Method {
		case "test/inspect":
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			if err := send(map[string]any{"id": m.ID, "result": map[string]any{"cwd": cwd, "home": os.Getenv("HOME"), "codex_home": os.Getenv("CODEX_HOME"), "ambient_key": os.Getenv("OPENAI_API_KEY")}}); err != nil {
				return err
			}
		case "test/echo":
			if err := send(map[string]any{"id": m.ID, "result": json.RawMessage(m.Params)}); err != nil {
				return err
			}
		case "test/reject":
			if err := send(map[string]any{"id": m.ID, "error": map[string]any{"code": -32001, "message": "fixture rejected", "data": map[string]any{"retryable": false}}}); err != nil {
				return err
			}
		case "test/server-request":
			id := json.RawMessage(`"7"`)
			if scenario == "numeric-server-id" {
				id = json.RawMessage(`7`)
			}
			if err := send(map[string]any{"id": id, "method": "item/tool/requestUserInput", "params": map[string]any{"threadId": "thr-test", "turnId": "turn-test", "itemId": "item-test", "questions": []any{}, "isBlocking": true}}); err != nil {
				return err
			}
			answer, err := read()
			if err != nil {
				return err
			}
			if !bytes.Equal(answer.ID, id) || answer.Method != "" || len(answer.Result) == 0 {
				return fmt.Errorf("server response changed RPC id or envelope")
			}
			if err := send(map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": "thr-test", "requestId": id}}); err != nil {
				return err
			}
			if err := send(map[string]any{"id": m.ID, "result": map[string]any{"answered": true}}); err != nil {
				return err
			}
		case "test/cancelled-call":
			if err := send(map[string]any{"method": "test/callSeen", "params": map[string]any{}}); err != nil {
				return err
			}
			next, err := read()
			if err != nil {
				return err
			}
			if next.Method != "test/echo" {
				return fmt.Errorf("cancelled input was replayed: %s", next.Method)
			}
			if err := send(map[string]any{"id": m.ID, "result": map[string]any{"value": "late-first"}}); err != nil {
				return err
			}
			if err := send(map[string]any{"id": next.ID, "result": map[string]any{"value": "second"}}); err != nil {
				return err
			}
		case "test/oversize":
			// No trailing newline: enforce the bound while reading, not after
			// an attacker chooses to complete a frame.
			if _, err := io.WriteString(os.Stdout, strings.Repeat("x", 2048)); err != nil {
				return err
			}
			_, err := io.Copy(io.Discard, r)
			return err
		case "test/flood":
			for i := 0; i < 8; i++ {
				if err := send(map[string]any{"id": fmt.Sprintf("approval-%d", i), "method": "item/commandExecution/requestApproval", "params": map[string]any{"threadId": "thr-test", "turnId": "turn-test", "itemId": fmt.Sprint(i)}}); err != nil {
					return err
				}
			}
			_, err := io.Copy(io.Discard, r)
			return err
		case "test/stall":
			if err := send(map[string]any{"method": "test/stallSeen", "params": map[string]any{}}); err != nil {
				return err
			}
			_, err := io.Copy(io.Discard, r)
			return err
		default:
			return fmt.Errorf("unexpected method %q", m.Method)
		}
	}
}

func testOptions(t *testing.T, scenario string) Options {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	home := filepath.Join(root, "home")
	codexHome := filepath.Join(root, "codex-home")
	for _, p := range []string{home, codexHome} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return Options{
		Program:    exe,
		Args:       []string{"-test.run=^TestCodexAppServerProcessHelper$"},
		Dir:        root,
		Env:        []string{"OTTO_CODEXAPP_TEST_HELPER=1", "OTTO_CODEXAPP_TEST_SCENARIO=" + scenario, "OTTO_CODEXAPP_TEST_PID_FILE=" + filepath.Join(root, "pid"), "HOME=" + home, "CODEX_HOME=" + codexHome},
		ClientName: "otto-test", ClientVersion: "0-test",
		MaxFrameBytes: 1024, MaxPending: 8, IncomingBuffer: 16,
	}
}

func openTestClient(t *testing.T, scenario string) (*Client, Options) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	o := testOptions(t, scenario)
	c, err := Open(ctx, o)
	if err != nil {
		t.Fatalf("Open real stdio peer: %v", err)
	}
	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		awaitDone(t, c)
	})
	return c, o
}

func awaitDone(t *testing.T, c *Client) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("transport did not join owned process/readers/writers")
	}
}

func callContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func nextMessage(t *testing.T, c *Client) Message {
	t.Helper()
	select {
	case m, ok := <-c.Incoming():
		if !ok {
			t.Fatalf("incoming closed: %v", c.Wait())
		}
		return m
	case <-time.After(2 * time.Second):
		t.Fatal("no protocol message")
		return Message{}
	}
}

func TestClientInitializeThenInitializedBeforeAnyCallAndExactEnvironment(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "synthetic-parent-value-must-not-leak")
	c, o := openTestClient(t, "")
	var got struct {
		CWD       string `json:"cwd"`
		Home      string `json:"home"`
		CodexHome string `json:"codex_home"`
		Ambient   string `json:"ambient_key"`
	}
	if err := c.Call(callContext(t), "test/inspect", map[string]any{}, &got); err != nil {
		t.Fatal(err)
	}
	if got.CWD != o.Dir || got.Home != filepath.Join(o.Dir, "home") || got.CodexHome != filepath.Join(o.Dir, "codex-home") || got.Ambient != "" {
		t.Fatalf("selected process scope was not exact: %+v", got)
	}
}

func TestClientCorrelatesConcurrentReversedReplies(t *testing.T) {
	c, _ := openTestClient(t, "reverse-replies")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, value := range []string{"alpha", "beta"} {
		wg.Add(1)
		go func(value string) {
			defer wg.Done()
			var got struct {
				Value string `json:"value"`
			}
			err := c.Call(callContext(t), "test/echo", map[string]string{"value": value}, &got)
			if err == nil && got.Value != value {
				err = fmt.Errorf("response crossed callers: want %s got %s", value, got.Value)
			}
			errs <- err
		}(value)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestClientRoutesNativeServerRequestAndPreservesRPCIDType(t *testing.T) {
	for _, scenario := range []string{"", "numeric-server-id"} {
		t.Run(scenario, func(t *testing.T) {
			c, _ := openTestClient(t, scenario)
			if err := c.Respond(callContext(t), json.RawMessage(`9999`), map[string]any{}); !errors.Is(err, ErrUnknownRequest) {
				t.Fatalf("unsolicited server response accepted: %v", err)
			}
			done := make(chan error, 1)
			go func() {
				var got struct {
					Answered bool `json:"answered"`
				}
				err := c.Call(callContext(t), "test/server-request", map[string]any{}, &got)
				if err == nil && !got.Answered {
					err = errors.New("server did not acknowledge routed answer")
				}
				done <- err
			}()
			m := nextMessage(t, c)
			want := `"7"`
			if scenario != "" {
				want = `7`
			}
			if m.Method != "item/tool/requestUserInput" || string(m.ID) != want {
				t.Fatalf("native request identity changed: %+v", m)
			}
			if err := c.Respond(callContext(t), m.ID, map[string]any{"answers": map[string]any{}}); err != nil {
				t.Fatal(err)
			}
			resolved := nextMessage(t, c)
			if resolved.Method != "serverRequest/resolved" {
				t.Fatalf("resolution notification lost: %+v", resolved)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if err := c.Respond(callContext(t), m.ID, map[string]any{}); !errors.Is(err, ErrUnknownRequest) {
				t.Fatalf("duplicate server response accepted: %v", err)
			}
		})
	}
}

func TestClientCancelledCallDoesNotConsumeNextCallOrReplayInput(t *testing.T) {
	c, _ := openTestClient(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { var ignored any; done <- c.Call(ctx, "test/cancelled-call", map[string]any{}, &ignored) }()
	if got := nextMessage(t, c); got.Method != "test/callSeen" {
		t.Fatalf("wrong synchronization notification: %s", got.Method)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel cause lost: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled call blocked")
	}
	var got struct {
		Value string `json:"value"`
	}
	if err := c.Call(callContext(t), "test/echo", map[string]string{"value": "second"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Value != "second" {
		t.Fatalf("late response consumed next request: %s", got.Value)
	}
}

func TestClientRPCErrorRemainsARequestFailureNotProcessDeath(t *testing.T) {
	c, _ := openTestClient(t, "")
	var ignored any
	err := c.Call(callContext(t), "test/reject", map[string]any{}, &ignored)
	var rpc *RPCError
	if !errors.As(err, &rpc) || rpc.Code != -32001 {
		t.Fatalf("lost native RPC error: %T %v", err, err)
	}
	var got map[string]string
	if err := c.Call(callContext(t), "test/echo", map[string]string{"value": "still-alive"}, &got); err != nil || got["value"] != "still-alive" {
		t.Fatalf("request error killed connection: %v %+v", err, got)
	}
}

func TestClientRejectsMalformedTruncatedAndRejectedInitialize(t *testing.T) {
	for _, scenario := range []string{"malformed-initialize", "truncated-initialize", "reject-initialize"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			c, err := Open(ctx, testOptions(t, scenario))
			if c != nil {
				_ = c.Close()
			}
			if err == nil {
				t.Fatal("invalid startup was accepted")
			}
			if scenario == "reject-initialize" {
				var rpc *RPCError
				if !errors.As(err, &rpc) || rpc.Code != -32600 {
					t.Fatalf("startup RPC cause lost: %v", err)
				}
			} else if !errors.Is(err, ErrProtocol) {
				t.Fatalf("invalid framing not classified: %v", err)
			}
		})
	}
}

func TestClientBoundsUnterminatedFrameAndClosesOwnedConnection(t *testing.T) {
	c, _ := openTestClient(t, "")
	var ignored any
	err := c.Call(callContext(t), "test/oversize", map[string]any{}, &ignored)
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("unbounded/inaccurate frame failure: %v", err)
	}
	awaitDone(t, c)
	if !errors.Is(c.Wait(), ErrFrameTooLarge) {
		t.Fatalf("terminal cause lost: %v", c.Wait())
	}
}

func TestClientIncomingBackpressureFailsClosedInsteadOfDroppingApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	o := testOptions(t, "")
	o.IncomingBuffer = 1
	c, err := Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var ignored any
	err = c.Call(callContext(t), "test/flood", map[string]any{}, &ignored)
	if !errors.Is(err, ErrBackpressure) {
		t.Fatalf("approval overflow was dropped or unbounded: %v", err)
	}
	awaitDone(t, c)
}

func TestClientStartupCancellationReturnsPromptlyAndReapsProcess(t *testing.T) {
	o := testOptions(t, "stall-initialize")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		client *Client
		err    error
	}
	done := make(chan outcome, 1)
	go func() { c, err := Open(ctx, o); done <- outcome{c, err} }()
	awaitPeerPID(t, o)
	cancel()
	select {
	case got := <-done:
		if got.client != nil {
			_ = got.client.Close()
		}
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("startup did not preserve cancellation: %v", got.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("startup cancellation did not join")
	}
	assertPeerReaped(t, o)
}

func TestClientParentCancellationJoinsInflightCallAndProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	o := testOptions(t, "")
	c, err := Open(ctx, o)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = c.Close() })
	done := make(chan error, 1)
	go func() {
		var ignored any
		done <- c.Call(context.Background(), "test/stall", map[string]any{}, &ignored)
	}()
	if m := nextMessage(t, c); m.Method != "test/stallSeen" {
		t.Fatalf("call was not in flight: %s", m.Method)
	}
	cancel()
	awaitDone(t, c)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pending call lost lifetime cause: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending call leaked")
	}
	assertPeerReaped(t, o)
}

func TestClientCloseIsJoinedIdempotentAndRejectsFurtherRequests(t *testing.T) {
	c, o := openTestClient(t, "")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	awaitDone(t, c)
	assertPeerReaped(t, o)
	var ignored any
	if err := c.Call(callContext(t), "test/echo", map[string]any{}, &ignored); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed transport accepted input: %v", err)
	}
}

func TestClientBoundsPendingRequestsWithoutKillingConnection(t *testing.T) {
	life, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	o := testOptions(t, "")
	o.MaxPending = 1
	c, err := Open(life, o)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { var ignored any; done <- c.Call(ctx, "test/stall", map[string]any{}, &ignored) }()
	if m := nextMessage(t, c); m.Method != "test/stallSeen" {
		t.Fatalf("call was not admitted: %s", m.Method)
	}
	var ignored any
	if err := c.Call(callContext(t), "test/echo", map[string]any{}, &ignored); !errors.Is(err, ErrPendingLimit) {
		t.Fatalf("pending bound not enforced: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("pending slot did not cancel")
	}
	select {
	case <-c.Done():
		t.Fatalf("a rejected admission killed transport: %v", c.Wait())
	default:
	}
}
