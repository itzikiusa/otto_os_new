package browserlive

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type sessionFixtureChild struct {
	done chan struct{}
	once sync.Once
}

func (c *sessionFixtureChild) Done() <-chan struct{} { return c.done }
func (c *sessionFixtureChild) Kill() error           { c.once.Do(func() { close(c.done) }); return nil }
func (c *sessionFixtureChild) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type sessionFixture struct {
	process       *ChromeProcess
	peer          net.Conn
	mu            sync.Mutex
	commands      []map[string]any
	navigateError string
	layout        any
	history       any
	box           any
	capture       string
	failEnable    bool
}

func newSessionFixture(t *testing.T) *sessionFixture {
	t.Helper()
	ours, peer := net.Pipe()
	conn, events := StartCDP(ours, ours)
	f := &sessionFixture{peer: peer, capture: base64.StdEncoding.EncodeToString([]byte("image fixture")), layout: map[string]any{"cssContentSize": map[string]any{"width": 20000, "height": 30000}}, box: map[string]any{"x": 4, "y": 5, "w": 6, "h": 7}}
	child := &sessionFixtureChild{done: make(chan struct{})}
	go func() {
		r := bufio.NewReader(peer)
		for {
			frame, e := ReadCDPMessage(r, CDPMaxMessageBytes)
			if e != nil {
				return
			}
			var cmd map[string]any
			if json.Unmarshal(frame, &cmd) != nil {
				return
			}
			f.mu.Lock()
			f.commands = append(f.commands, cmd)
			method, _ := cmd["method"].(string)
			var result any = map[string]any{}
			var failure any
			switch method {
			case "Browser.getVersion":
				result = map[string]any{"product": "Chrome/fixture"}
			case "Target.createBrowserContext":
				result = map[string]any{"browserContextId": "context-fixture"}
			case "Target.createTarget":
				result = map[string]any{"targetId": "target-fixture"}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "session-fixture"}
			case "Page.getNavigationHistory":
				result = map[string]any{"currentIndex": 1, "entries": []any{map[string]any{"id": 1}, map[string]any{"id": 2}, map[string]any{"id": 3}}}
				if f.history != nil {
					result = f.history
				}
			case "Page.navigate":
				if f.navigateError != "" {
					result = map[string]any{"errorText": f.navigateError}
				}
			case "Page.getLayoutMetrics":
				result = f.layout
			case "Runtime.evaluate":
				result = map[string]any{"result": map[string]any{"value": f.box}}
			case "Page.captureScreenshot":
				result = map[string]any{"data": f.capture}
			case "Fetch.enable":
				if f.failEnable {
					failure = map[string]any{"code": -1, "message": "cannot intercept"}
				}
			}
			f.mu.Unlock()
			reply := map[string]any{"id": cmd["id"], "result": result}
			if failure != nil {
				delete(reply, "result")
				reply["error"] = failure
			}
			b, _ := json.Marshal(reply)
			b = append(b, 0)
			if _, e = peer.Write(b); e != nil {
				return
			}
			if method == "Browser.close" {
				_ = child.Kill()
				_ = peer.Close()
				return
			}

		}
	}()
	root := t.TempDir()
	p, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, LaunchSpec{Build: Chrome, UserDataDir: root + "/udd", Viewport: DefaultViewport()}, DownloadQuarantine, root+"/downloads", ProcessOptions{Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: child, Conn: conn, BrowserEvents: events}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	f.process = p
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := p.Shutdown(ctx); e != nil {
			t.Error("fake process cleanup did not join", e)
		}
		peer.Close()
	})
	return f
}
func (f *sessionFixture) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.commands {
		if c["method"] == method {
			n++
		}
	}
	return n
}
func (f *sessionFixture) last(method string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.commands) - 1; i >= 0; i-- {
		if f.commands[i]["method"] == method {
			return f.commands[i]
		}
	}
	return nil
}
func newFixtureSession(t *testing.T, f *sessionFixture) *LiveSession {
	t.Helper()
	s, e := CreateLiveSession(context.Background(), f.process, OpenParams{TabID: "tab", WorkspaceID: "workspace", OwnerID: "owner", Profile: EphemeralProfile, Viewport: DefaultViewport()}, t.TempDir(), NoopHooks{}, SessionOptions{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		s.Close(ctx, "closed")
	})
	return s
}
func TestLiveSessionCreateAndClosePrivateCDP(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	info := s.Info()
	if !s.IsLive() || s.State() != SessionReady || info.TabID != "tab" || info.OwnerID != "owner" || info.Engine != "remote" || info.Version != "fixture" || info.URL != "about:blank" {
		t.Fatal(info)
	}
	if f.process.SessionCount() != 1 {
		t.Fatal("unregistered target")
	}
	if f.count("Page.enable") != 1 || f.count("Emulation.setDeviceMetricsOverride") != 1 {
		t.Fatal("domains not enabled")
	}
	s.Close(context.Background(), "closed")
	if s.IsLive() || s.State() != SessionClosed || f.process.SessionCount() != 0 {
		t.Fatal(s.Info())
	}
	if f.count("Target.closeTarget") != 1 || f.count("Target.disposeBrowserContext") != 1 {
		t.Fatal("target/context leaked")
	}
}
func TestLiveSessionViewersAndControlPrivateCDP(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	var handles []*ViewerHandle
	for i := 0; i < MaxViewers; i++ {
		v, e := s.Attach("user", true)
		if e != nil {
			t.Fatal(e)
		}
		handles = append(handles, v)
	}
	if _, e := s.Attach("other", true); e == nil {
		t.Fatal("viewer cap bypassed")
	}
	if s.IdleFor(time.Now()) != nil {
		t.Fatal("viewed session idles")
	}
	v := handles[0]
	v.Handle(context.Background(), ClientMsg{Type: "control", Action: "take_over"})
	if s.Controller() != ControllerHuman {
		t.Fatal(s.Info())
	}
	if e := s.AgentAcquire(); e == nil {
		t.Fatal("agent stole human control")
	}
	for _, v := range handles {
		v.Close()
	}
	if s.Controller() != ControllerAgent {
		t.Fatal("last human did not return waiting agent")
	}
	s.AgentRelease()
	if s.Controller() != ControllerNone || s.IdleFor(time.Now()) == nil {
		t.Fatal(s.Info())
	}
}
func TestLiveSessionNavigationAndScreenshotPrivateCDP(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	url := "https://8.8.8.8/"
	if e := s.Navigate(context.Background(), NavGoto, &url); e != nil {
		t.Fatal(e)
	}
	if e := s.Navigate(context.Background(), NavGoto, nil); e == nil {
		t.Fatal("missing goto URL")
	}
	blocked := "http://127.0.0.1/"
	if e := s.Navigate(context.Background(), NavGoto, &blocked); e == nil {
		t.Fatal("unguarded navigation")
	}
	if e := s.Navigate(context.Background(), NavBack, nil); e != nil {
		t.Fatal(e)
	}
	if f.last("Page.navigateToHistoryEntry")["params"].(map[string]any)["entryId"] != float64(1) {
		t.Fatal("back chose wrong history entry")
	}
	shot, e := s.Screenshot(context.Background(), ScreenshotRequest{Mode: ScreenshotFullPage, Format: ImageJPEG})
	if e != nil || string(shot.Bytes) != "image fixture" || shot.MIME != "image/jpeg" {
		t.Fatal(shot, e)
	}
	params := f.last("Page.captureScreenshot")["params"].(map[string]any)
	clip := params["clip"].(map[string]any)
	if clip["width"] != float64(16384) || clip["height"] != float64(16384) || params["quality"] != float64(80) {
		t.Fatal(params)
	}
	empty := " "
	if _, e := s.Screenshot(context.Background(), ScreenshotRequest{Mode: ScreenshotElement, Selector: &empty, Format: ImagePNG}); e == nil {
		t.Fatal("empty selector accepted")
	}
}

func TestLiveSessionFractionalHistoryIsNotInteger(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	f.mu.Lock()
	f.history = map[string]any{"currentIndex": 1.5, "entries": []any{map[string]any{"id": 11}, map[string]any{"id": 12}}}
	f.mu.Unlock()
	before := f.count("Page.navigateToHistoryEntry")
	if e := s.Navigate(context.Background(), NavBack, nil); e != nil {
		t.Fatal(e)
	}
	if f.count("Page.navigateToHistoryEntry") != before {
		t.Fatal("fractional CDP history index became integer")
	}
}
func waitSessionCommand(t *testing.T, f *sessionFixture, method string, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if f.count(method) >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%s: got %d want >=%d", method, f.count(method), n)
}
func nextSessionFrame(t *testing.T, v *ViewerHandle) FrameHeader {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		out, ok := v.Recv(ctx)
		if !ok {
			t.Fatal("viewer closed before frame")
		}
		if out.Frame != nil {
			header, _, valid := DecodeFrame(out.Frame)
			if !valid {
				t.Fatal("invalid binary frame")
			}
			return header
		}
	}
}
func TestLiveSessionScreencastLatestFrameAndChromeBackpressure(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	v, e := s.Attach("watcher", false)
	if e != nil {
		t.Fatal(e)
	}
	defer v.Close()
	for i := 1; i <= 4; i++ {
		raw, _ := json.Marshal(map[string]any{"sessionId": i, "data": base64.StdEncoding.EncodeToString([]byte("jpeg fixture")), "metadata": map[string]any{"deviceWidth": 640, "deviceHeight": 480, "pageScaleFactor": 1.0}})
		s.onEvent(&CDPEvent{Method: "Page.screencastFrame", Params: raw})
	}
	first, second := nextSessionFrame(t, v), nextSessionFrame(t, v)
	if first.Seq != 1 || second.Seq != 2 || first.Width != 640 || first.Height != 480 {
		t.Fatal(first, second)
	}
	waitSessionCommand(t, f, "Page.screencastFrameAck", 1)
	if f.count("Page.screencastFrameAck") != 1 {
		t.Fatal("Chrome ack bypassed saturated viewers")
	}
	v.Handle(context.Background(), ClientMsg{Type: "ack", Seq: 1})
	last := nextSessionFrame(t, v)
	if last.Seq != 4 {
		t.Fatal("retained stale frame", last)
	}
	waitSessionCommand(t, f, "Page.screencastFrameAck", 2)
	if s.Controller() != ControllerNone {
		t.Fatal("view-only ACK acquired driving authority")
	}
}
func TestLiveSessionViewOnlyWarningAndRevokedDrive(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	v, e := s.Attach("watcher", false)
	if e != nil {
		t.Fatal(e)
	}
	defer v.Close()
	for i := 0; i < 2; i++ {
		v.Handle(context.Background(), ClientMsg{Type: "text", Text: "secret"})
	}
	warnings := 0
	for {
		select {
		case out := <-v.queue:
			if strings.Contains(out.Text, `"code":"forbidden"`) {
				warnings++
			}
		default:
			goto drained
		}
	}
drained:
	if warnings != 1 || f.count("Input.insertText") != 0 || s.Controller() != ControllerNone {
		t.Fatal(warnings, s.Info())
	}
	v.SetCanDrive(true)
	v.Handle(context.Background(), ClientMsg{Type: "text", Text: "hello"})
	waitSessionCommand(t, f, "Input.insertText", 1)
	v.SetCanDrive(false)
	v.Handle(context.Background(), ClientMsg{Type: "text", Text: "blocked"})
	if f.count("Input.insertText") != 1 {
		t.Fatal("revoked viewer drove")
	}
}
