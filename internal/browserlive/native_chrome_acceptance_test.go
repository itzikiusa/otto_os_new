//go:build browser_live_acceptance

package browserlive

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"otto/internal/orderedjson"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These opt-in tests must be run by the root acceptance owner only. Normal
// builds exclude this file, and selecting the tag alone cannot launch Chrome.
func nativeAcceptanceBinary(t *testing.T) string {
	t.Helper()
	if os.Getenv("OTTO_BROWSER_LIVE_ACCEPTANCE_ROOT") != "1" {
		t.Skip("root acceptance owner must set OTTO_BROWSER_LIVE_ACCEPTANCE_ROOT=1")
	}
	binary, exists := os.LookupEnv("OTTO_TEST_CHROME_BIN")
	if !exists {
		t.Fatal("set OTTO_TEST_CHROME_BIN")
	}
	if !ordinaryFile(binary) {
		t.Fatalf("Chromium executable is not a regular file: %s", binary)
	}
	return binary
}
func nativeStartProcess(t *testing.T, binary, root string, proxy *GuardProxy) *ChromeProcess {
	t.Helper()
	ctx := context.Background()
	key := ProcessKey{Ephemeral: true}
	process, e := StartChromeProcess(ctx, key, LaunchSpec{Binary: binary, Build: Chrome, UserDataDir: key.UserDataDir(root), Viewport: DefaultViewport(), ExtraArgs: proxy.ChromeArgs(), LogPath: root + "/chrome.log"}, DownloadBlock, root+"/downloads", ProcessOptions{})
	if e != nil {
		var cleanup ProcessCleanupOwner
		if errors.As(e, &cleanup) {
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := cleanup.WaitCleanup(ctx); err != nil {
					t.Error("failed native setup cleanup did not join", err)
				}
			})
		}
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := process.Shutdown(ctx); e != nil {
			t.Error("Chromium cleanup", e)
		}
	})
	t.Logf("CHROME_START version=%s browser_fetch=%t profile=%s test_pid=%d", process.Version, process.BrowserFetch, root, os.Getpid())
	return process
}
func nativeCreateSession(t *testing.T, process *ChromeProcess, root, tab string) *LiveSession {
	t.Helper()
	session, e := CreateLiveSession(context.Background(), process, OpenParams{TabID: tab, WorkspaceID: "fixture", OwnerID: "fixture", Profile: EphemeralProfile, Viewport: DefaultViewport()}, root, NoopHooks{}, SessionOptions{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		session.Close(ctx, "closed")
		select {
		case <-session.CloseDone():
		case <-ctx.Done():
			t.Error("session cleanup did not join")
		}
	})
	return session
}
func nativeEvaluate(t *testing.T, session *LiveSession, expression string) any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return nativeEvaluateContext(t, ctx, session, expression)
}
func nativeEvaluateContext(t *testing.T, ctx context.Context, session *LiveSession, expression string) any {
	t.Helper()
	raw, e := session.process.Conn.CallOptionalWithTimeout(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "awaitPromise": true, "returnByValue": true}, &session.sid, 15*time.Second)
	if e != nil {
		t.Fatal("real Chromium must answer within workload deadline", e)
	}
	var reply map[string]json.RawMessage
	if e = json.Unmarshal(raw, &reply); e != nil {
		t.Fatal(e)
	}
	if _, exists := reply["exceptionDetails"]; exists {
		t.Fatalf("evaluation exception: %s", raw)
	}
	var result struct {
		Value any `json:"value"`
	}
	if e = json.Unmarshal(reply["result"], &result); e != nil {
		t.Fatal(e)
	}
	return result.Value
}
func nativeWait(t *testing.T, timeout, interval time.Duration, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal(message)
		}
		time.Sleep(interval)
	}
}

type nativeObserver struct {
	process  *ChromeProcess
	sid      string
	events   *EventStream
	cancel   context.CancelFunc
	done     chan struct{}
	blocked  atomic.Uint64
	failures atomic.Uint64
	once     sync.Once
}

func nativeObserveNetwork(t *testing.T, session *LiveSession) *nativeObserver {
	t.Helper()
	raw, e := session.process.Conn.CallOptional(context.Background(), "Target.attachToTarget", map[string]any{"targetId": session.targetID, "flatten": true}, nil)
	if e != nil {
		t.Fatal(e)
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if e = json.Unmarshal(raw, &attached); e != nil || attached.SessionID == "" {
		t.Fatal(string(raw), e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	observer := &nativeObserver{process: session.process, sid: attached.SessionID, events: NewEventStream(), cancel: cancel, done: make(chan struct{})}
	session.process.Conn.Route(observer.sid, observer.events)
	go func() {
		defer close(observer.done)
		for {
			event, e := observer.events.Next(ctx)
			if e != nil {
				return
			}
			var params map[string]any
			_ = json.Unmarshal(event.Params, &params)
			if event.Method == "Network.loadingFailed" {
				observer.failures.Add(1)
				reason, _ := params["blockedReason"].(string)
				text, _ := params["errorText"].(string)
				if reason == "inspector" && strings.HasPrefix(text, "net::ERR_BLOCKED_BY_CLIENT") {
					observer.blocked.Add(1)
				}
			}
			event.Release()
		}
	}()
	if _, e = session.process.Conn.CallOptional(context.Background(), "Network.enable", orderedjson.New(), &observer.sid); e != nil {
		observer.Close()
		t.Fatal(e)
	}
	t.Cleanup(observer.Close)
	return observer
}
func (o *nativeObserver) Close() {
	o.once.Do(func() { o.process.Conn.Unroute(o.sid); o.cancel(); o.events.Close(); <-o.done })
}

type nativeFramePump struct {
	viewer *ViewerHandle
	frames atomic.Uint64
	cancel context.CancelFunc
	done   chan struct{}
	errors chan error
	once   sync.Once
}

func nativeAttachViewer(t *testing.T, session *LiveSession) *nativeFramePump {
	t.Helper()
	viewer, e := session.Attach("fixture", true)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	pump := &nativeFramePump{viewer: viewer, cancel: cancel, done: make(chan struct{}), errors: make(chan error, 1)}
	go func() {
		defer close(pump.done)
		for {
			out, ok := viewer.Recv(ctx)
			if !ok {
				return
			}
			if out.Frame != nil {
				header, _, valid := DecodeFrame(out.Frame)
				if !valid {
					pump.errors <- errors.New("invalid native frame envelope")
					return
				}
				pump.frames.Add(1)
				viewer.Handle(ctx, ClientMsg{Type: "ack", Seq: header.Seq})
			}
		}
	}()
	t.Cleanup(func() {
		pump.Close()
		select {
		case e := <-pump.errors:
			t.Error(e)
		default:
		}
	})
	return pump
}
func (p *nativeFramePump) Join(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("viewer task did not finish")
	}
	select {
	case e := <-p.errors:
		t.Fatal(e)
	default:
	}
}
func (p *nativeFramePump) Close() { p.once.Do(func() { p.cancel(); p.viewer.Close(); <-p.done }) }
func nativeStopProcess(t *testing.T, process *ChromeProcess) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if e := process.Shutdown(ctx); e != nil {
		t.Fatal(e)
	}
	if !process.Conn.IsClosed() {
		t.Fatal("CDP pipe survived process shutdown")
	}
}
func nativeCloseSession(t *testing.T, session *LiveSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	session.Close(ctx, "closed")
	select {
	case <-session.CloseDone():
	case <-ctx.Done():
		t.Fatal("session cleanup did not finish")
	}
}
func nativeCloseProxy(t *testing.T, proxy *GuardProxy) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := proxy.Close(ctx); e != nil {
		t.Fatal(e)
	}
}

func TestNativeChromeMissingBinaryErrors(t *testing.T) {
	nativeAcceptanceBinary(t)
	root := t.TempDir()
	_, e := LaunchChrome(context.Background(), LaunchSpec{Binary: "/definitely/not/a/chrome", Build: Chrome, UserDataDir: root + "/udd", Viewport: DefaultViewport(), LogPath: root + "/chrome.log"})
	if e == nil {
		t.Fatal("launching missing binary succeeded")
	}
}
func TestNativeChromeFD3And4Echo(t *testing.T) {
	nativeAcceptanceBinary(t)
	root := t.TempDir()
	script := root + "/fake-chrome.sh"
	if e := os.WriteFile(script, []byte("#!/bin/sh\nexec cat <&3 >&4\n"), 0755); e != nil {
		t.Fatal(e)
	}
	launched, e := LaunchChrome(context.Background(), LaunchSpec{Binary: script, Build: ChromeHeadlessShell, UserDataDir: root + "/udd", Viewport: DefaultViewport(), LogPath: root + "/chrome.log"})
	if e != nil {
		t.Fatal(e)
	}
	defer launched.Conn.Shutdown()
	defer func() {
		_ = launched.Child.Kill()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := launched.Child.Wait(ctx); errors.Is(e, context.DeadlineExceeded) {
			t.Error(e)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, e := launched.Conn.CallOptional(ctx, "Browser.getVersion", orderedjson.New(), nil)
	if e != nil {
		t.Fatal("fd3/fd4 echo did not answer within10s", e)
	}
	if string(result) != "null" {
		t.Fatal("echo without result must resolve to JSON null", string(result))
	}
	_ = launched.Child.Kill()
	wait, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = launched.Child.Wait(wait)
	select {
	case <-launched.Conn.Closed():
	case <-wait.Done():
		t.Fatal("echo transport did not observe child exit")
	}
	if err := launched.Conn.Close(wait); err != nil {
		t.Fatal("echo CDP workers did not join", err)
	}
	// Source chrome.rs:266 requires try_recv to fail after the child exits.
	select {
	case event, ok := <-launched.BrowserEvents.queue:
		if ok {
			event.Release()
			t.Fatal("echo left an unexpected browser event")
		}
	default:
	}
}

func nativeWaitListenerReclaimed(t *testing.T, address string, timeout time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		connection, e := (&net.Dialer{}).DialContext(ctx, "tcp", address)
		if ctx.Err() != nil {
			if connection != nil {
				connection.Close()
			}
			t.Fatal("proxy listener was not reclaimed before deadline", ctx.Err())
		}
		if e != nil {
			return
		}
		connection.Close()
		runtime.Gosched()
	}
}
