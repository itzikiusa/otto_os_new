package browserlive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"otto/internal/netguard"
	"strconv"
	"sync"
	"testing"
	"time"
)

type runtimeChild struct {
	done chan struct{}
	once sync.Once
}

func (c *runtimeChild) Done() <-chan struct{} { return c.done }
func (c *runtimeChild) Kill() error           { c.once.Do(func() { close(c.done) }); return nil }
func (c *runtimeChild) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type runtimeCDPRig struct {
	conn          *CDPConn
	events        *EventStream
	child         *runtimeChild
	peer          net.Conn
	done          chan struct{}
	mu            sync.Mutex
	targets       int
	closedTargets []string
	commands      []string
}

func newRuntimeCDPRig(t *testing.T) *runtimeCDPRig {
	t.Helper()
	ours, peer := net.Pipe()
	conn, events := StartCDP(ours, ours)
	rig := &runtimeCDPRig{conn: conn, events: events, peer: peer, child: &runtimeChild{done: make(chan struct{})}, done: make(chan struct{})}
	go func() {
		defer close(rig.done)
		reader := bufio.NewReader(peer)
		for {
			frame, e := ReadCDPMessage(reader, CDPMaxMessageBytes)
			if e != nil {
				return
			}
			var command map[string]any
			if json.Unmarshal(frame, &command) != nil {
				return
			}
			method, _ := command["method"].(string)
			rig.mu.Lock()
			rig.commands = append(rig.commands, method)
			var result any = map[string]any{}
			switch method {
			case "Browser.getVersion":
				result = map[string]any{"product": "Chrome/runtime-fixture"}
			case "Target.createBrowserContext":
				result = map[string]any{"browserContextId": fmtRuntimeID("context", rig.targets)}
			case "Target.createTarget":
				rig.targets++
				result = map[string]any{"targetId": fmtRuntimeID("target", rig.targets)}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": fmtRuntimeID("session", rig.targets)}
			case "Target.closeTarget":
				params, _ := command["params"].(map[string]any)
				target, _ := params["targetId"].(string)
				rig.closedTargets = append(rig.closedTargets, target)
				result = map[string]any{"success": true}
			case "Page.getNavigationHistory":
				result = map[string]any{"currentIndex": 0, "entries": []any{map[string]any{"id": 1}}}
			}
			rig.mu.Unlock()
			reply, _ := json.Marshal(map[string]any{"id": command["id"], "result": result})
			if _, e = peer.Write(append(reply, 0)); e != nil {
				return
			}
			if method == "Browser.close" {
				rig.child.Kill()
			}
		}
	}()
	t.Cleanup(func() {
		rig.child.Kill()
		peer.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := conn.Close(ctx); e != nil {
			t.Error(e)
		}
		select {
		case <-rig.done:
		case <-ctx.Done():
			t.Error("fixture responder did not join")
		}
	})
	return rig
}
func fmtRuntimeID(prefix string, n int) string { return prefix + "-" + strconv.Itoa(n) }
func (r *runtimeCDPRig) process(t *testing.T) *ChromeProcess {
	t.Helper()
	root := t.TempDir()
	process, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, LaunchSpec{Build: Chrome, UserDataDir: root + "/udd", Viewport: DefaultViewport()}, DownloadQuarantine, root+"/downloads", ProcessOptions{Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: r.child, Conn: r.conn, BrowserEvents: r.events}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := process.Shutdown(ctx); e != nil {
			t.Error(e)
		}
	})
	return process
}
func TestRuntimeSourceProcessReapingWaitsForOpen(t *testing.T) {
	rig := newRuntimeCDPRig(t)
	process := rig.process(t)
	runtime := runtimeFixture(t, nil)
	process.Conn.Shutdown()
	rig.child.Kill()
	runtime.processes[ProcessKey{Ephemeral: true}] = process
	if e := runtime.acquireOpen(context.Background()); e != nil {
		t.Fatal(e)
	}
	finished := make(chan error, 1)
	go func() { finished <- runtime.Sweep(context.Background()) }()
	select {
	case e := <-finished:
		t.Fatal("reaping ran during in-flight open", e)
	default:
	}
	runtime.processMu.Lock()
	count := len(runtime.processes)
	runtime.processMu.Unlock()
	if count != 1 {
		t.Fatal(count)
	}
	runtime.releaseOpen()
	if e := <-finished; e != nil {
		t.Fatal(e)
	}
	runtime.processMu.Lock()
	count = len(runtime.processes)
	runtime.processMu.Unlock()
	if count != 0 {
		t.Fatal(count)
	}
}
func TestRuntimeSourceStaleJanitorPreservesReplacement(t *testing.T) {
	for _, crashed := range []bool{false, true} {
		t.Run(strconv.FormatBool(crashed), func(t *testing.T) {
			rig := newRuntimeCDPRig(t)
			process := rig.process(t)
			runtime := runtimeFixture(t, nil)
			params := fixtureOpenParams()
			old, e := CreateLiveSession(context.Background(), process, params, runtime.DataDir(), NoopHooks{}, SessionOptions{Guard: &netguard.Guard{}})
			if e != nil {
				t.Fatal(e)
			}
			defer old.Close(context.Background(), "closed")
			if crashed {
				old.OnTargetGone(true)
			}
			snapshot := []runtimeSessionSnapshot{{"tab1", old}}
			replacement, e := CreateLiveSession(context.Background(), process, params, runtime.DataDir(), NoopHooks{}, SessionOptions{Guard: &netguard.Guard{}})
			if e != nil {
				t.Fatal(e)
			}
			runtime.sessions["tab1"] = replacement
			runtime.sweepSessions(context.Background(), snapshot, time.Now(), 0)
			if !replacement.IsLive() || runtime.Session("tab1") != replacement {
				t.Fatal("replacement was removed")
			}
			rig.mu.Lock()
			closed := append([]string(nil), rig.closedTargets...)
			rig.mu.Unlock()
			if len(closed) != 0 {
				t.Fatal("replacement target closed", closed)
			}
			runtime.Close(context.Background(), "tab1", "closed")
			if replacement.IsLive() {
				t.Fatal("explicit close stayed live")
			}
			rig.mu.Lock()
			closed = append([]string(nil), rig.closedTargets...)
			rig.mu.Unlock()
			if len(closed) != 1 || closed[0] != "target-2" {
				t.Fatal(closed)
			}
		})
	}
}

// No listener or DNS is needed for runtime pool admission: the production
// GuardProxy owner is exercised over this in-memory listener.
type runtimeListener struct {
	done chan struct{}
	once sync.Once
}

func (l *runtimeListener) Accept() (net.Conn, error) { <-l.done; return nil, net.ErrClosed }
func (l *runtimeListener) Close() error              { l.once.Do(func() { close(l.done) }); return nil }
func (l *runtimeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}
}
func TestRuntimeOpenReattachOwnershipSettingsAndShutdown(t *testing.T) {
	rig := newRuntimeCDPRig(t)
	process := rig.process(t)
	runtime := runtimeFixture(t, func(options *RuntimeOptions) {
		binary := options.DataDir + "/fixture-browser"
		if e := os.WriteFile(binary, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		options.LookupEnv = func(key string) (string, bool) {
			if key == ChromeBinaryEnvironment {
				return binary, true
			}
			return "", false
		}
		options.StartProxy = func(ctx context.Context) (*GuardProxy, error) {
			return StartGuardProxyWithIO(ctx, nil, &runtimeListener{done: make(chan struct{})}, nil)
		}
		options.StartProcess = func(context.Context, ProcessKey, LaunchSpec, DownloadPolicy, string, ProcessOptions) (*ChromeProcess, error) {
			return process, nil
		}
	})
	session, created, e := runtime.Open(context.Background(), fixtureOpenParams())
	if e != nil || !created {
		t.Fatal(created, e)
	}
	same, created, e := runtime.Open(context.Background(), fixtureOpenParams())
	if e != nil || created || same != session {
		t.Fatal(created, e)
	}
	other := fixtureOpenParams()
	other.OwnerID = "other"
	_, _, e = runtime.Open(context.Background(), other)
	var live *LiveError
	if !errors.As(e, &live) || live.Kind != LiveConflict {
		t.Fatal(e)
	}
	if len(runtime.SessionsIn("w1")) != 1 || len(runtime.SessionsIn("elsewhere")) != 0 {
		t.Fatal("workspace filtering")
	}
	settings := runtime.Settings()
	settings.Headed = true
	runtime.SetSettings(settings)
	if !runtime.Settings().Headed || process.Headed {
		t.Fatal("running build should retain launch settings")
	}
	status := runtime.Status()
	if status.Processes != 1 || status.Sessions != 1 {
		t.Fatal(status)
	}
	if !runtime.Close(context.Background(), "tab1", "closed") || runtime.Close(context.Background(), "tab1", "closed") {
		t.Fatal("idempotent close")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = runtime.Shutdown(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-session.CloseDone():
	default:
		t.Fatal("session cleanup not joined")
	}
	if !process.IsDead() {
		t.Fatal("process survived shutdown")
	}
}

func TestRuntimeOverridePrecedesUnsupportedPlatform(t *testing.T) {
	sentinel := errors.New("injected launch admission")
	runtime := runtimeFixture(t, func(options *RuntimeOptions) {
		options.Platform = func() string { return "" }
		binary := options.DataDir + "/override-browser"
		if e := os.WriteFile(binary, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		options.LookupEnv = func(key string) (string, bool) {
			if key == ChromeBinaryEnvironment {
				return binary, true
			}
			return "", false
		}
		options.StartProxy = func(ctx context.Context) (*GuardProxy, error) {
			return StartGuardProxyWithIO(ctx, nil, &runtimeListener{done: make(chan struct{})}, nil)
		}
		options.StartProcess = func(context.Context, ProcessKey, LaunchSpec, DownloadPolicy, string, ProcessOptions) (*ChromeProcess, error) {
			return nil, sentinel
		}
	})
	_, _, e := runtime.Open(context.Background(), fixtureOpenParams())
	if !errors.Is(e, sentinel) {
		t.Fatal("explicit source binary override must precede platform check", e)
	}
	status := runtime.Status()
	if status.PlatformSupported {
		t.Fatal(status)
	}
	for _, build := range status.Builds {
		if build.Installed || build.Path != nil || build.Source != nil {
			t.Fatal("unsupported status still reports uninstalled", build)
		}
	}
}
