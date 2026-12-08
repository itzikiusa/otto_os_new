package browserlive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeChromeChild struct {
	done  chan struct{}
	once  sync.Once
	kills atomic.Int32
	err   error
}

func newFakeChromeChild() *fakeChromeChild { return &fakeChromeChild{done: make(chan struct{})} }
func (c *fakeChromeChild) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return c.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *fakeChromeChild) Kill() error {
	c.kills.Add(1)
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *fakeChromeChild) Done() <-chan struct{} { return c.done }
func TestInjectedLaunchFailureClosesFDsAndTruncatesLog(t *testing.T) {
	d := t.TempDir()
	s := launchSourceSpec(Chrome, false)
	s.UserDataDir = filepath.Join(d, "profile")
	s.LogPath = filepath.Join(d, "logs", "c.log")
	eq(t, os.MkdirAll(filepath.Dir(s.LogPath), 0700), nil)
	eq(t, os.WriteFile(s.LogPath, []byte("old log"), 0600), nil)
	var captured *exec.Cmd
	expected := errors.New("injected start failure")
	_, e := launchChromeWithStarter(s, func(cmd *exec.Cmd) (ChromeChild, error) { captured = cmd; return nil, expected })
	yes(t, errors.Is(e, expected))
	eq(t, len(captured.ExtraFiles), 2)
	eq(t, captured.Args[0], s.Binary)
	eq(t, captured.Args[1:], ChromeArgs(s))
	for _, f := range captured.ExtraFiles {
		_, e = f.Stat()
		yes(t, e != nil)
	}
	b, e := os.ReadFile(s.LogPath)
	eq(t, e, nil)
	eq(t, string(b), "")
	m, e := os.Stat(s.UserDataDir)
	eq(t, e, nil)
	eq(t, m.Mode().Perm(), os.FileMode(0700))
}
func TestRetainedChildHasOneWaitAndOriginalKill(t *testing.T) {
	var waits, kills atomic.Int32
	release := make(chan struct{})
	expected := errors.New("exit result")
	c := retainChromeChild(nil, func() error { waits.Add(1); <-release; return expected }, func() error { kills.Add(1); close(release); return nil })
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); yes(t, errors.Is(c.Wait(context.Background()), expected)) }()
	}
	eq(t, c.Kill(), nil)
	wg.Wait()
	eq(t, waits.Load(), int32(1))
	eq(t, kills.Load(), int32(1))
	yes(t, errors.Is(c.Wait(context.Background()), expected))
}

type processTestRig struct {
	conn      *CDPConn
	events    *EventStream
	commands  chan map[string]any
	child     *fakeChromeChild
	close     func()
	fetchFail bool
}

func newProcessRig(t *testing.T, fetchFail bool) *processTestRig {
	t.Helper()
	r, w := io.Pipe()
	br, bw := io.Pipe()
	c, ev := StartCDP(r, bw)
	rig := &processTestRig{conn: c, events: ev, commands: make(chan map[string]any, 1024), child: newFakeChromeChild(), fetchFail: fetchFail}
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(br)
		for {
			b, e := reader.ReadBytes(0)
			if e != nil {
				return
			}
			var cmd map[string]any
			if json.Unmarshal(b[:len(b)-1], &cmd) != nil {
				return
			}
			rig.commands <- cmd
			id := cmd["id"]
			result := map[string]any{}
			if cmd["method"] == "Browser.getVersion" {
				result["product"] = "Chrome/123.4/ignored"
			}
			reply := map[string]any{"id": id, "result": result}
			if cmd["method"] == "Fetch.enable" && fetchFail {
				reply = map[string]any{"id": id, "error": map[string]any{"message": "unsupported", "code": -32601}}
			}
			out, _ := json.Marshal(reply)
			if _, e = w.Write(append(out, 0)); e != nil {
				return
			}
			if cmd["method"] == "Browser.close" {
				rig.child.once.Do(func() { close(rig.child.done) })
			}
		}
	}()
	rig.close = func() {
		c.Shutdown()
		_ = w.Close()
		_ = br.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = c.Close(ctx)
		<-done
	}
	t.Cleanup(rig.close)
	return rig
}
func (r *processTestRig) next(t *testing.T, method string) map[string]any {
	t.Helper()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case c := <-r.commands:
		eq(t, c["method"], method)
		return c
	case <-timer.C:
		t.Fatal("missing command", method)
		return nil
	}
}
func processFromRig(t *testing.T, r *processTestRig, opts ProcessOptions) *ChromeProcess {
	t.Helper()
	opts.Launch = func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: r.child, Conn: r.conn, BrowserEvents: r.events}, nil
	}
	d := t.TempDir()
	spec := launchSourceSpec(Chrome, false)
	spec.UserDataDir = filepath.Join(d, "udd")
	p, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, spec, DownloadQuarantine, filepath.Join(d, "downloads"), opts)
	eq(t, e, nil)
	for _, method := range []string{"Browser.getVersion", "Target.setDiscoverTargets", "Fetch.enable", "Browser.setDownloadBehavior"} {
		r.next(t, method)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	return p
}
func pausedEvent(requestID, method string, resourceType *string, session *string) *CDPEvent {
	req := map[string]any{"requestId": requestID, "frameId": "target", "request": map[string]any{"url": "https://public.example/path?token=1", "method": method}}
	if resourceType != nil {
		req["resourceType"] = *resourceType
	}
	b, _ := json.Marshal(req)
	ev := &CDPEvent{Method: "Fetch.requestPaused", Params: b}
	if session != nil {
		ev.SessionID = *session
		ev.SessionPresent = true
	}
	return ev
}
func TestSourceProcessGuardOverloadFailsImmediately(t *testing.T) {
	r := newProcessRig(t, false)
	p := processFromRig(t, r, ProcessOptions{})
	for i := 0; i < GuardSlots; i++ {
		p.guardSlots <- struct{}{}
	}
	p.OnPaused(pausedEvent("overflow", "GET", nil, nil))
	c := r.next(t, "Fetch.failRequest")
	params := c["params"].(map[string]any)
	eq(t, params["requestId"], "overflow")
	eq(t, params["errorReason"], "BlockedByClient")
	for i := 0; i < GuardSlots; i++ {
		<-p.guardSlots
	}
}
func TestSourceProcessCachedResourceBurst(t *testing.T) {
	r := newProcessRig(t, false)
	p := processFromRig(t, r, ProcessOptions{})
	p.verdicts.Insert(OriginKey("https://public.example/"), true, time.Now())
	for i := 0; i < 128; i++ {
		p.OnBrowserEvent(pausedEvent("resource", "GET", sp("Image"), sp("page-session")))
	}
	for i := 0; i < 128; i++ {
		c := r.next(t, "Fetch.continueRequest")
		eq(t, c["sessionId"], "page-session")
	}
}
func TestSourceProcessFastPathRequiresFreshSafePositive(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		allowed      *bool
		age          time.Duration
	}{{"denied", "GET", bp(false), 0}, {"expired", "GET", bp(true), VerdictTTL}, {"uncached", "GET", nil, 0}, {"post", "POST", bp(true), 0}, {"delete", "DELETE", bp(true), 0}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRig(t, false)
			p := processFromRig(t, r, ProcessOptions{})
			if tc.allowed != nil {
				p.verdicts.Insert(OriginKey("https://public.example/"), *tc.allowed, time.Now().Add(-tc.age))
			}
			for i := 0; i < GuardSlots; i++ {
				p.guardSlots <- struct{}{}
			}
			p.OnBrowserEvent(pausedEvent(tc.name, tc.method, sp("Document"), sp("page-session")))
			c := r.next(t, "Fetch.failRequest")
			eq(t, c["sessionId"], "page-session")
			eq(t, c["params"].(map[string]any)["requestId"], tc.name)
			for i := 0; i < GuardSlots; i++ {
				<-p.guardSlots
			}
		})
	}
}

type processSink struct {
	mu              sync.Mutex
	agent           bool
	gone            []bool
	blocked, popup  []string
	download        []string
	title, url, dir string
	context         *string
	held            int
}

func (s *processSink) AgentDrives() bool { return s.agent }
func (s *processSink) HoldOutward(context.Context, Paused, *string) {
	s.mu.Lock()
	s.held++
	s.mu.Unlock()
}
func (s *processSink) OnTargetInfo(title, url string) {
	s.mu.Lock()
	s.title = title
	s.url = url
	s.mu.Unlock()
}
func (s *processSink) OnTargetGone(crashed bool) {
	s.mu.Lock()
	s.gone = append(s.gone, crashed)
	s.mu.Unlock()
}
func (s *processSink) NotifyBlocked(host string) {
	s.mu.Lock()
	s.blocked = append(s.blocked, host)
	s.mu.Unlock()
}
func (s *processSink) NotifyPopup(url string) {
	s.mu.Lock()
	s.popup = append(s.popup, url)
	s.mu.Unlock()
}
func (s *processSink) DownloadsDir() string { return s.dir }
func (s *processSink) ContextID() *string   { return s.context }
func (s *processSink) NotifyDownload(status, filename string, n *uint64) {
	s.mu.Lock()
	s.download = append(s.download, status+":"+filename)
	s.mu.Unlock()
}
func eventForProcess(method string, params any) *CDPEvent {
	b, _ := json.Marshal(params)
	return &CDPEvent{Method: method, Params: b}
}
func TestProcessSetupRegistrationEventsAndShutdown(t *testing.T) {
	r := newProcessRig(t, true)
	p := processFromRig(t, r, ProcessOptions{})
	eq(t, p.Version, "123.4")
	yes(t, !p.BrowserFetch)
	yes(t, p.AgentRequiresInterception())
	n := time.Now()
	yes(t, p.EmptyFor(n) != nil)
	s := &processSink{}
	release := p.Register("target", s)
	eq(t, p.SessionCount(), 1)
	eq(t, p.EmptyFor(n), (*time.Duration)(nil))
	p.OnBrowserEvent(eventForProcess("Target.targetInfoChanged", map[string]any{"targetInfo": map[string]any{"targetId": "target", "title": "Title", "url": "https://example.com"}}))
	eq(t, s.title, "Title")
	p.OnBrowserEvent(eventForProcess("Target.targetCrashed", map[string]any{"targetId": "target"}))
	eq(t, s.gone, []bool{true})
	release()
	release()
	eq(t, p.SessionCount(), 0)
	yes(t, p.EmptyFor(time.Now()) != nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	eq(t, p.Shutdown(ctx), nil)
	yes(t, p.IsDead())
	eq(t, r.child.kills.Load(), int32(0))
}
func TestProcessDownloadContextSizeAndQuarantine(t *testing.T) {
	r := newProcessRig(t, false)
	marked := make(chan string, 1)
	p := processFromRig(t, r, ProcessOptions{Quarantine: func(ctx context.Context, path string) { marked <- path }})
	d := t.TempDir()
	s := &processSink{dir: d, context: sp("CTX")}
	release := p.Register("target", s)
	defer release()
	p.OnBrowserEvent(eventForProcess("Browser.downloadWillBegin", map[string]any{"guid": "over", "frameId": "target", "suggestedFilename": "../../evil"}))
	p.OnBrowserEvent(eventForProcess("Browser.downloadProgress", map[string]any{"guid": "over", "state": "inProgress", "receivedBytes": float64(MaxDownloadBytes + 1)}))
	c := r.next(t, "Browser.cancelDownload")
	eq(t, c["params"].(map[string]any)["browserContextId"], "CTX")
	p.OnBrowserEvent(eventForProcess("Browser.downloadWillBegin", map[string]any{"guid": "ok", "frameId": "target", "suggestedFilename": "safe.pdf"}))
	p.OnBrowserEvent(eventForProcess("Browser.downloadProgress", map[string]any{"guid": "ok", "state": "completed", "receivedBytes": 5}))
	select {
	case path := <-marked:
		eq(t, path, filepath.Join(d, "ok"))
	case <-time.After(time.Second):
		t.Fatal("quarantine not invoked")
	}
	deadline := time.Now().Add(time.Second)
	for {
		b, e := os.ReadFile(filepath.Join(d, "ok.json"))
		if e == nil {
			var v map[string]any
			eq(t, json.Unmarshal(b, &v), nil)
			eq(t, v["filename"], "safe.pdf")
			eq(t, v["bytes"], float64(5))
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(e)
		}
		time.Sleep(time.Millisecond)
	}
	s.mu.Lock()
	eq(t, s.download, []string{"blocked:_.._evil", "quarantined:safe.pdf"})
	s.mu.Unlock()
}
func TestProcessBlockedAndOutwardDecisions(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		r := newProcessRig(t, false)
		p := processFromRig(t, r, ProcessOptions{CheckURL: func(context.Context, string) bool { return allowed }})
		s := &processSink{agent: true}
		release := p.Register("target", s)
		p.OnPaused(pausedEvent("r", "POST", sp("Document"), sp("")))
		if allowed {
			deadline := time.Now().Add(time.Second)
			for {
				s.mu.Lock()
				held := s.held
				s.mu.Unlock()
				if held == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("outward action not held")
				}
				time.Sleep(time.Millisecond)
			}
		} else {
			c := r.next(t, "Fetch.failRequest")
			eq(t, c["sessionId"], "")
			deadline := time.Now().Add(time.Second)
			for {
				s.mu.Lock()
				blocked := len(s.blocked)
				s.mu.Unlock()
				if blocked == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("blocked navigation not notified")
				}
				time.Sleep(time.Millisecond)
			}
		}
		release()
	}
}
func TestProcessRegistrationLeaseCannotDeleteReplacement(t *testing.T) {
	r := newProcessRig(t, false)
	p := processFromRig(t, r, ProcessOptions{})
	old := p.Register("target", &processSink{})
	newer := p.Register("target", &processSink{})
	old()
	eq(t, p.SessionCount(), 1)
	newer()
	eq(t, p.SessionCount(), 0)
}

func TestProcessShutdownKillsAfterGraceWithRetainedHandle(t *testing.T) {
	r := newProcessRig(t, false)
	p := processFromRig(t, r, ProcessOptions{After: func(time.Duration) <-chan time.Time { c := make(chan time.Time, 1); c <- time.Now(); return c }})
	forced := newFakeChromeChild()
	p.child = forced
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	eq(t, p.Shutdown(ctx), nil)
	eq(t, forced.kills.Load(), int32(1))
	select {
	case <-forced.Done():
	default:
		t.Fatal("child not reaped")
	}
}
func TestProcessClosedRegistrationCannotRetainSink(t *testing.T) {
	r := newProcessRig(t, false)
	p := processFromRig(t, r, ProcessOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	eq(t, p.Shutdown(ctx), nil)
	release := p.Register("late", &processSink{})
	eq(t, p.SessionCount(), 0)
	release()
}
func TestProcessTargetGoneReleasesRegistration(t *testing.T) {
	for _, method := range []string{"Target.targetDestroyed", "Target.targetCrashed"} {
		r := newProcessRig(t, false)
		p := processFromRig(t, r, ProcessOptions{})
		s := &processSink{}
		p.Register("target", s)
		p.OnBrowserEvent(eventForProcess(method, map[string]any{"targetId": "target"}))
		eq(t, p.SessionCount(), 0)
		yes(t, p.EmptyFor(time.Now()) != nil)
	}
}
func TestProcessSetupFailureKillsAndReapsInjectedChild(t *testing.T) {
	r := newProcessRig(t, false)
	r.conn.Shutdown()
	opts := ProcessOptions{Launch: func(context.Context, LaunchSpec) (*Launched, error) {
		return &Launched{Child: r.child, Conn: r.conn, BrowserEvents: r.events}, nil
	}}
	s := launchSourceSpec(Chrome, false)
	s.UserDataDir = filepath.Join(t.TempDir(), "udd")
	_, e := StartChromeProcess(context.Background(), ProcessKey{Ephemeral: true}, s, DownloadBlock, "unused", opts)
	var live *LiveError
	yes(t, errors.As(e, &live))
	eq(t, live.Kind, LiveEngine)
	yes(t, strings.Contains(e.Error(), "chromium did not answer on the CDP pipe"))
	eq(t, r.child.kills.Load(), int32(1))
	select {
	case <-r.child.Done():
	default:
		t.Fatal("unreaped failed child")
	}
}
func TestProcessPopupPolicy(t *testing.T) {
	r := newProcessRig(t, false)
	tick := make(chan time.Time, 1)
	p := processFromRig(t, r, ProcessOptions{After: func(time.Duration) <-chan time.Time { return tick }})
	sink := &processSink{}
	release := p.Register("opener", sink)
	defer release()
	p.OnBrowserEvent(eventForProcess("Target.targetCreated", map[string]any{"targetInfo": map[string]any{"targetId": "popup", "openerId": "opener", "type": "page", "url": "https://example.com/popup"}}))
	c := r.next(t, "Target.closeTarget")
	eq(t, c["params"].(map[string]any)["targetId"], "popup")
	sink.mu.Lock()
	eq(t, sink.popup, []string{"https://example.com/popup"})
	sink.mu.Unlock()
	p.OnBrowserEvent(eventForProcess("Target.targetCreated", map[string]any{"targetInfo": map[string]any{"targetId": "script", "openerId": "opener", "type": "page", "url": "about:blank"}}))
	tick <- time.Now()
	c = r.next(t, "Target.closeTarget")
	eq(t, c["params"].(map[string]any)["targetId"], "script")
}
