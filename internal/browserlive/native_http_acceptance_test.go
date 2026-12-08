//go:build browser_live_acceptance

package browserlive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

type nativeHTTPFixture struct {
	listener    net.Listener
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	paths       map[string]struct{}
	connections map[net.Conn]struct{}
	closing     bool
	once        sync.Once
	wg          sync.WaitGroup
	done        chan struct{}
	errors      chan error
}

func newNativeHTTPFixture(t *testing.T) *nativeHTTPFixture {
	t.Helper()
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	fixture := &nativeHTTPFixture{listener: listener, ctx: ctx, cancel: cancel, paths: make(map[string]struct{}), connections: make(map[net.Conn]struct{}), done: make(chan struct{}), errors: make(chan error, 1)}
	fixture.wg.Add(1)
	go func() {
		defer fixture.wg.Done()
		for {
			connection, e := listener.Accept()
			if e != nil {
				if ctx.Err() == nil {
					fixture.fail(fmt.Errorf("fixture accept: %w", e))
				}
				return
			}
			fixture.mu.Lock()
			if fixture.closing {
				fixture.mu.Unlock()
				connection.Close()
				continue
			}
			fixture.connections[connection] = struct{}{}
			fixture.wg.Add(1)
			fixture.mu.Unlock()
			go func() {
				defer fixture.wg.Done()
				defer func() {
					connection.Close()
					fixture.mu.Lock()
					delete(fixture.connections, connection)
					fixture.mu.Unlock()
				}()
				fixture.serve(connection)
			}()
		}
	}()
	go func() { fixture.wg.Wait(); close(fixture.done) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := fixture.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return fixture
}
func (f *nativeHTTPFixture) fail(e error) {
	select {
	case f.errors <- e:
	default:
	}
}
func (f *nativeHTTPFixture) check(t *testing.T) {
	t.Helper()
	select {
	case e := <-f.errors:
		t.Fatal(e)
	default:
	}
}
func (f *nativeHTTPFixture) pathCount() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.paths) }
func (f *nativeHTTPFixture) serve(connection net.Conn) {
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	request := make([]byte, 0, 1024)
	var b [1]byte
	for !bytes.HasSuffix(request, []byte("\r\n\r\n")) {
		if _, e := io.ReadFull(connection, b[:]); e != nil {
			if e != io.EOF && f.ctx.Err() == nil {
				f.fail(fmt.Errorf("fixture request did not complete: %w", e))
			}
			return
		}
		request = append(request, b[0])
		if len(request) >= 8192 {
			f.fail(errors.New("fixture headers reached8192bytes"))
			return
		}
	}
	if !utf8.Valid(request) {
		f.fail(errors.New("fixture request is not UTF-8"))
		return
	}
	fields := strings.Fields(string(request))
	if len(fields) < 2 {
		f.fail(errors.New("fixture request has no path"))
		return
	}
	path := fields[1]
	contentType := "text/plain"
	var body string
	if path == "/" {
		body = "<!doctype html><title>Owned HTTP fixture</title><link rel=icon href=data:,><h1>Healthy HTTP bursts</h1><input id=entry><main></main>"
		contentType = "text/html"
	} else if strings.HasPrefix(path, "/asset/") {
		f.mu.Lock()
		_, duplicate := f.paths[path]
		f.paths[path] = struct{}{}
		f.mu.Unlock()
		if duplicate {
			f.fail(fmt.Errorf("asset fetched twice: %s", path))
			return
		}
		body = "owned-body:" + path
	} else {
		f.fail(fmt.Errorf("unexpected fixture request: %s", path))
		return
	}
	response := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n%s", contentType, len(body), body)
	if e := writeProxyBytes(connection, []byte(response)); e != nil && f.ctx.Err() == nil {
		f.fail(fmt.Errorf("fixture response: %w", e))
		return
	}
	if tcp, ok := connection.(*net.TCPConn); ok {
		if e := tcp.CloseWrite(); e != nil && f.ctx.Err() == nil {
			f.fail(e)
		}
	}
}
func (f *nativeHTTPFixture) Close(ctx context.Context) error {
	f.once.Do(func() {
		f.mu.Lock()
		f.closing = true
		f.cancel()
		all := make([]net.Conn, 0, len(f.connections))
		for connection := range f.connections {
			all = append(all, connection)
		}
		f.mu.Unlock()
		f.listener.Close()
		for _, connection := range all {
			connection.Close()
		}
	})
	select {
	case <-f.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestNativeChromiumPositiveHTTPBurstsPreserveBodiesInputAndFrames(t *testing.T) {
	binary := nativeAcceptanceBinary(t)
	root := t.TempDir()
	fixture := newNativeHTTPFixture(t)
	local := fixture.listener.Addr().String()
	public := "198.20.0.1:8123"
	proxyListener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	// This substitution happens only after the production vetter has accepted a
	// pinned address. Every unmatched target is refused without a socket dial.
	proxy, e := StartGuardProxyWithIO(context.Background(), nil, proxyListener, func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != public {
			return nil, errors.New("unmapped fixture target")
		}
		return (&net.Dialer{}).DialContext(ctx, network, local)
	})
	if e != nil {
		proxyListener.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { nativeCloseProxy(t, proxy) })
	proxyPort := proxy.Port()
	process := nativeStartProcess(t, binary, root, proxy)
	session := nativeCreateSession(t, process, root, "positive-http-probe")
	observer := nativeObserveNetwork(t, session)
	viewer := nativeAttachViewer(t, session)
	target := "http://" + public + "/"
	if e = session.Navigate(context.Background(), NavGoto, &target); e != nil {
		t.Fatal(e)
	}
	loadContext, cancelLoad := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelLoad()
	for nativeEvaluateContext(t, loadContext, session, "!!document.querySelector('#entry')") != true {
		select {
		case <-loadContext.Done():
			t.Fatal("positive fixture did not load its input")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancelLoad()
	if origin := nativeEvaluate(t, session, "location.origin"); origin != "http://198.20.0.1:8123" {
		t.Fatal(origin)
	}
	observations := make([]map[string]any, 0, 3)
	for round := 0; round < 3; round++ {
		started := time.Now()
		expression := fmt.Sprintf(`Promise.all(Array.from({length:128}, async (_,i) => {
  const path='/asset/%d/'+i;
  const response=await fetch(path, {cache:'no-store'});
  if(!response.ok) throw new Error('HTTP '+response.status);
  const body=await response.text();
  if(body!=='owned-body:'+path) throw new Error('wrong body '+path);
  return body;
 }))`, round)
		value := nativeEvaluate(t, session, expression)
		bodies, ok := value.([]any)
		if !ok || len(bodies) != 128 {
			t.Fatal("wrong body count", value)
		}
		for i := 0; i < 128; i++ {
			if bodies[i] != fmt.Sprintf("owned-body:/asset/%d/%d", round, i) {
				t.Fatal(round, i, bodies[i])
			}
		}
		fixture.check(t)
		if fixture.pathCount() != (round+1)*128 {
			t.Fatal(fixture.pathCount())
		}
		nativeEvaluate(t, session, "document.querySelector('input').value=''; document.querySelector('input').focus(); true")
		input := fmt.Sprintf("round-%d", round)
		if e = session.DispatchInput(context.Background(), ClientMsg{Type: "text", Text: input}); e != nil {
			t.Fatal(e)
		}
		if value := nativeEvaluate(t, session, "document.querySelector('input').value"); value != input {
			t.Fatal(value, input)
		}
		before := viewer.frames.Load()
		nativeEvaluate(t, session, fmt.Sprintf("document.querySelector('h1').textContent='HTTP round %d'; true", round))
		nativeWait(t, 5*time.Second, 10*time.Millisecond, func() bool { return viewer.frames.Load() != before }, "fresh input/render must progress after each burst")
		if !session.IsLive() {
			t.Fatal("positive HTTP session closed")
		}
		if process.Conn.IsClosed() {
			t.Fatal("positive HTTP pipe closed")
		}
		if observer.failures.Load() != 0 {
			t.Fatal("positive HTTP network failures", observer.failures.Load())
		}
		observations = append(observations, map[string]any{"round": round, "bodies": 128, "elapsed_ms": float64(time.Since(started)) / float64(time.Millisecond), "frames_total": viewer.frames.Load()})
		time.Sleep(2 * time.Second)
	}
	screenshot, e := session.Screenshot(context.Background(), DefaultScreenshotRequest())
	if e != nil {
		t.Fatal(e)
	}
	if len(screenshot.Bytes) <= 100 {
		t.Fatal("empty screenshot", len(screenshot.Bytes))
	}
	nativeCloseSession(t, session)
	viewer.Join(t)
	if process.SessionCount() != 0 {
		t.Fatal("positive fixture target remained registered")
	}
	observer.Close()
	nativeStopProcess(t, process)
	nativeCloseProxy(t, proxy)
	cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e = fixture.Close(cleanup); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(fixture.ctx.Err(), context.Canceled) {
		t.Fatal("fixture was not canceled")
	}
	fixture.check(t)
	proxyAddress := fmt.Sprintf("127.0.0.1:%d", proxyPort)
	nativeWaitListenerReclaimed(t, proxyAddress, 2*time.Second)
	if connection, e := net.Dial("tcp", local); e == nil {
		connection.Close()
		t.Fatal("HTTP listener was not reclaimed")
	}
	if e = os.RemoveAll(root); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("owned profile was not removed", e)
	}
	t.Logf("CHROME_RESULT observations=%v bodies=%d network_failures=%d frames=%d screenshot_bytes=%d closed=true profile_removed=true", observations, fixture.pathCount(), observer.failures.Load(), viewer.frames.Load(), len(screenshot.Bytes))
}
