package browserlive

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const InputTimeout = 5 * time.Second
const MoveCoalesce = 8 * time.Millisecond
const CursorProbeEvery = 100 * time.Millisecond
const DialogAutoDismiss = 60 * time.Second
const OutwardApprovalTimeout = 600 * time.Second
const ViewerQueue = 64

type OpenParams struct {
	TabID, WorkspaceID, OwnerID, Profile string
	Viewport                             Viewport
	URL                                  *string
}

// HistoryControlsProjector computes display-only controls from a CDP snapshot's
// current position and size. The host owns all entries and navigation.
type HistoryControlsProjector func(context.Context, int64, int64) (back, forward, ok bool)

type SessionOptions struct {
	Guard          *netguard.Guard
	Now            func() time.Time
	After          func(time.Duration) <-chan time.Time
	ProjectHistory HistoryControlsProjector
}
type ViewerOut struct {
	Text  string
	Frame []byte
}
type liveViewer struct {
	user             string
	canDrive, warned bool
	queue            chan ViewerOut
	flow             ViewerFlow[[]byte]
}
type sessionInner struct {
	state                     SessionState
	url, title                string
	loading, back, forward    bool
	viewport                  Viewport
	control                   ControlLock
	createdAt, lastActivityAt string
	lastActivity              time.Time
	screencast                bool
	adaptive                  *Adaptive
	pendingAck                *int64
	lastMove, lastProbe       time.Time
	cursor                    string
	dialogSeq                 uint64
	historyApplied            uint64
}
type LiveSession struct {
	TabID, WorkspaceID, OwnerID, Profile string
	process                              *ChromeProcess
	targetID, sid                        string
	contextID                            *string
	downloadsDir, dataDir                string
	hooks                                LiveHooks
	options                              SessionOptions
	mu                                   sync.Mutex
	inner                                sessionInner
	viewMu                               sync.Mutex
	viewers                              map[uint64]*liveViewer
	nextViewer                           atomic.Uint64
	frameSeq                             atomic.Uint64
	historySeq                           atomic.Uint64
	closed                               atomic.Bool
	events                               *EventStream
	ctx                                  context.Context
	cancel                               context.CancelFunc
	eventDone                            chan struct{}
	closeDone                            chan struct{}
	unregister                           func()
	workMu                               sync.Mutex
	workWG                               sync.WaitGroup
}

func CreateLiveSession(ctx context.Context, process *ChromeProcess, p OpenParams, dataDir string, hooks LiveHooks, options SessionOptions) (*LiveSession, error) {
	if hooks == nil {
		hooks = NoopHooks{}
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.After == nil {
		options.After = time.After
	}
	if options.Guard == nil {
		options.Guard = &netguard.Guard{}
	}
	conn := process.Conn
	vp := p.Viewport.Clamped()
	var contextID *string
	if process.Key.Ephemeral {
		r, e := sessionCall(ctx, conn, "Target.createBrowserContext", map[string]any{"disposeOnDetach": true}, nil, CDPCallTimeout)
		if e != nil {
			return nil, e
		}
		id, ok := valueField(r, "browserContextId").(string)
		if !ok {
			return nil, &LiveError{Kind: LiveEngine, Message: "no browserContextId"}
		}
		contextID = &id
	}
	downloads := process.DownloadsDir
	if process.Key.Ephemeral {
		downloads = EphemeralDownloadsDir(dataDir, p.WorkspaceID, p.OwnerID)
	}
	target, sid, e := createSessionTarget(ctx, process, contextID, downloads, vp)
	if e != nil {
		if contextID != nil {
			// A failed HTTP request must not cancel disposal of the context
			// already created for it. Await the source's bounded cleanup call.
			cleanup, cancel := context.WithTimeout(context.Background(), CDPCallTimeout)
			_, _ = conn.CallOptional(cleanup, "Target.disposeBrowserContext", map[string]any{"browserContextId": *contextID}, nil)
			cancel()
		}
		return nil, e
	}
	now := options.Now()
	sctx, cancel := context.WithCancel(context.Background())
	s := &LiveSession{TabID: p.TabID, WorkspaceID: p.WorkspaceID, OwnerID: p.OwnerID, Profile: p.Profile, process: process, targetID: target, sid: sid, contextID: contextID, downloadsDir: downloads, dataDir: dataDir, hooks: hooks, options: options, viewers: make(map[uint64]*liveViewer), events: NewEventStream(), ctx: sctx, cancel: cancel, eventDone: make(chan struct{}), closeDone: make(chan struct{}), inner: sessionInner{state: SessionStarting, url: "about:blank", viewport: vp, createdAt: installTime(now), lastActivity: now, lastActivityAt: installTime(now), adaptive: NewAdaptive(now), cursor: "default"}}
	conn.Route(sid, s.events)
	s.unregister = process.Register(target, s)
	go s.eventLoop()
	if e = s.enableDomains(ctx, vp); e != nil {
		s.Close(ctx, "closed")
		return nil, e
	}
	s.mu.Lock()
	s.inner.state = SessionReady
	s.mu.Unlock()
	s.BroadcastState()
	if p.URL != nil {
		_ = s.Navigate(ctx, NavGoto, p.URL)
	}
	s.hooks.SessionChanged(s.Info())
	return s, nil
}
func sessionCall(ctx context.Context, conn *CDPConn, method string, params any, sid *string, timeout time.Duration) (any, error) {
	raw, e := conn.CallOptionalWithTimeout(ctx, method, params, sid, timeout)
	if e != nil {
		return nil, CDPLive(e)
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return nil, &LiveError{Kind: LiveEngine, Message: e.Error(), Cause: e}
	}
	return v, nil
}
func createSessionTarget(ctx context.Context, p *ChromeProcess, contextID *string, dir string, vp Viewport) (string, string, error) {
	if contextID != nil {
		if _, e := sessionCall(ctx, p.Conn, "Browser.setDownloadBehavior", DownloadBehavior(p.DownloadPolicy, dir, contextID), nil, CDPCallTimeout); e != nil {
			return "", "", e
		}
	}
	create := map[string]any{"url": "about:blank", "width": vp.Width, "height": vp.Height}
	if contextID != nil {
		create["browserContextId"] = *contextID
	}
	r, e := sessionCall(ctx, p.Conn, "Target.createTarget", create, nil, CDPCallTimeout)
	if e != nil {
		return "", "", e
	}
	target, ok := valueField(r, "targetId").(string)
	if !ok {
		return "", "", &LiveError{Kind: LiveEngine, Message: "Target.createTarget: no targetId"}
	}
	r, e = sessionCall(ctx, p.Conn, "Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, nil, CDPCallTimeout)
	if e != nil {
		return "", "", e
	}
	sid, ok := valueField(r, "sessionId").(string)
	if !ok {
		return "", "", &LiveError{Kind: LiveEngine, Message: "Target.attachToTarget: no sessionId"}
	}
	return target, sid, nil
}
func (s *LiveSession) enableDomains(ctx context.Context, vp Viewport) error {
	conn := s.process.Conn
	if !s.process.BrowserFetch {
		if _, e := conn.CallOptional(ctx, "Fetch.enable", map[string]any{"patterns": []any{map[string]any{"urlPattern": "*", "requestStage": "Request"}}}, &s.sid); e != nil {
			return &LiveError{Kind: LiveEngine, Message: "cannot intercept this page's requests: " + e.Error(), Cause: e}
		}
	}
	if _, e := conn.CallOptional(ctx, "Page.enable", orderedjson.New(), &s.sid); e != nil {
		return CDPLive(e)
	}
	_, _ = conn.CallOptional(ctx, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, &s.sid)
	_, _ = conn.CallOptional(ctx, "Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, &s.sid)
	_, e := conn.CallOptional(ctx, "Emulation.setDeviceMetricsOverride", MetricsParams(vp), &s.sid)
	return CDPLive(e)
}
func (s *LiveSession) Info() LiveSessionInfo {
	s.viewMu.Lock()
	viewers := uint32(len(s.viewers))
	s.viewMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	i := &s.inner
	return LiveSessionInfo{TabID: s.TabID, WorkspaceID: s.WorkspaceID, OwnerID: s.OwnerID, Engine: "remote", Build: s.process.Build, Version: s.process.Version, Profile: s.Profile, Headed: s.process.Headed, State: i.state, URL: i.url, Title: i.title, Loading: i.loading, CanGoBack: i.back, CanGoForward: i.forward, Viewport: i.viewport, Controller: i.control.Kind(), ControllerUserID: i.control.HumanUser(), Viewers: viewers, CreatedAt: i.createdAt, LastActivityAt: i.lastActivityAt}
}
func (s *LiveSession) State() SessionState { s.mu.Lock(); defer s.mu.Unlock(); return s.inner.state }
func (s *LiveSession) IsLive() bool {
	return !s.closed.Load() && (s.State() == SessionStarting || s.State() == SessionReady)
}
func (s *LiveSession) AgentDrives() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.control.AgentDrives()
}
func (s *LiveSession) DownloadsDir() string { return s.downloadsDir }
func (s *LiveSession) ContextID() *string {
	if s.contextID == nil {
		return nil
	}
	v := *s.contextID
	return &v
}
func (s *LiveSession) ViewerCount() int {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	return len(s.viewers)
}
func (s *LiveSession) IdleFor(now time.Time) *time.Duration {
	if s.ViewerCount() != 0 {
		return nil
	}
	s.mu.Lock()
	elapsed := max(time.Duration(0), now.Sub(s.inner.lastActivity))
	s.mu.Unlock()
	return &elapsed
}
func (s *LiveSession) touch() {
	now := s.options.Now()
	s.mu.Lock()
	s.inner.lastActivity = now
	s.inner.lastActivityAt = installTime(now)
	s.mu.Unlock()
}
func (s *LiveSession) BroadcastState() {
	info := s.Info()
	s.broadcast(ServerMsg{Type: "state", Session: &info})
}
func (s *LiveSession) NotifyBlocked(host string) {
	s.broadcast(ServerMsg{Type: "blocked", Host: host, Reason: "ssrf"})
}
func (s *LiveSession) NotifyPopup(url string) { s.broadcast(ServerMsg{Type: "popup", URL: url}) }
func (s *LiveSession) NotifyDownload(status, filename string, bytes *uint64) {
	s.broadcast(ServerMsg{Type: "download", Status: status, Filename: filename, Bytes: bytes})
}
func (s *LiveSession) sendTo(id uint64, message ServerMsg) {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	if v := s.viewers[id]; v != nil {
		select {
		case v.queue <- ViewerOut{Text: message.ToJSON()}:
		default:
		}
	}
}
func (s *LiveSession) broadcast(message ServerMsg) {
	text := message.ToJSON()
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	for id, v := range s.viewers {
		select {
		case v.queue <- ViewerOut{Text: text}:
		default:
			close(v.queue)
			delete(s.viewers, id)
		}
	}
}
func (s *LiveSession) Attach(user string, canDrive bool) (*ViewerHandle, error) {
	if !s.IsLive() {
		return nil, &LiveError{Kind: LiveNotFound}
	}
	id := s.nextViewer.Add(1)
	v := &liveViewer{user: user, canDrive: canDrive, queue: make(chan ViewerOut, ViewerQueue)}
	s.viewMu.Lock()
	if len(s.viewers) >= MaxViewers {
		s.viewMu.Unlock()
		return nil, &LiveError{Kind: LiveConflict, Message: fmt.Sprintf("at most %d viewers per live session", MaxViewers)}
	}
	s.viewers[id] = v
	s.viewMu.Unlock()
	s.touch()
	s.BroadcastState()
	s.stopScreencast()
	s.startScreencast()
	return &ViewerHandle{ID: id, queue: v.queue, session: s}, nil
}
func (s *LiveSession) detach(id uint64) {
	s.viewMu.Lock()
	v := s.viewers[id]
	if v == nil {
		s.viewMu.Unlock()
		return
	}
	delete(s.viewers, id)
	close(v.queue)
	remainingUser := 0
	for _, other := range s.viewers {
		if other.user == v.user {
			remainingUser++
		}
	}
	remaining := len(s.viewers)
	s.viewMu.Unlock()
	if remainingUser == 0 {
		s.mu.Lock()
		s.inner.control.HumanLeft(v.user)
		s.mu.Unlock()
	}
	if remaining == 0 {
		s.stopScreencast()
	}
	s.touch()
	s.BroadcastState()
}
func (s *LiveSession) startScreencast() {
	s.mu.Lock()
	s.inner.screencast = true
	p := s.inner.adaptive.Params()
	vp := s.inner.viewport
	s.mu.Unlock()
	scale := min(vp.DeviceScaleFactor, 2.0)
	s.process.Conn.SendOptional("Page.startScreencast", map[string]any{"format": "jpeg", "quality": p.Quality, "maxWidth": uint32(math.Round(float64(vp.Width) * scale)), "maxHeight": uint32(math.Round(float64(vp.Height) * scale)), "everyNthFrame": p.EveryNthFrame}, &s.sid)
}
func (s *LiveSession) stopScreencast() {
	s.mu.Lock()
	s.inner.screencast = false
	s.inner.pendingAck = nil
	s.mu.Unlock()
	s.process.Conn.SendOptional("Page.stopScreencast", orderedjson.New(), &s.sid)
}
func (s *LiveSession) restartScreencast() {
	s.mu.Lock()
	on := s.inner.screencast
	s.mu.Unlock()
	if on {
		s.stopScreencast()
		s.startScreencast()
	}
}
func (s *LiveSession) ackChrome(id int64) {
	s.process.Conn.SendOptional("Page.screencastFrameAck", map[string]any{"sessionId": id}, &s.sid)
}
func (s *LiveSession) Controller() ControllerKind {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inner.control.Kind()
}
func (s *LiveSession) AgentAcquire() error {
	s.mu.Lock()
	changed, e := s.inner.control.AgentAcquire()
	s.mu.Unlock()
	if e != nil {
		return &LiveError{Kind: LiveAgentPaused, Cause: e}
	}
	if changed {
		s.BroadcastState()
	}
	return nil
}
func (s *LiveSession) AgentRelease() {
	s.mu.Lock()
	changed := s.inner.control.AgentRelease()
	s.mu.Unlock()
	if changed {
		s.BroadcastState()
	}
}
func (s *LiveSession) Control(user string, action ControlAction) bool {
	s.mu.Lock()
	changed := false
	if action == ControlTakeOver {
		changed = s.inner.control.TakeOver(user)
	} else {
		changed = s.inner.control.HandBack()
	}
	s.mu.Unlock()
	if changed {
		s.touch()
		s.BroadcastState()
		s.audit("browser.live.control", &user, map[string]any{"action": string(action)})
	}
	return changed
}
func (s *LiveSession) Navigate(ctx context.Context, action NavAction, url *string) error {
	params := any(orderedjson.New())
	method := ""
	switch action {
	case NavGoto:
		if url == nil {
			return &LiveError{Kind: LiveInvalid, Message: "url is required for goto"}
		}
		target, e := ValidateNavURL(ctx, *url, s.options.Guard)
		if e != nil {
			return e
		}
		r, e := sessionCall(ctx, s.process.Conn, "Page.navigate", map[string]any{"url": target}, &s.sid, CDPCallTimeout)
		if e != nil {
			return e
		}
		failure, _ := valueField(r, "errorText").(string)
		if failure != "" {
			if strings.Contains(failure, "ERR_BLOCKED_BY_CLIENT") {
				return &LiveError{Kind: LiveBlocked, Message: HostOf(target)}
			}
			return &LiveError{Kind: LiveEngine, Message: "navigation failed: " + failure}
		}
		return nil
	case NavBack, NavForward:
		r, e := sessionCall(ctx, s.process.Conn, "Page.getNavigationHistory", params, &s.sid, CDPCallTimeout)
		if e != nil {
			return e
		}
		index := sessionI64(valueField(r, "currentIndex"), 0)
		entries, _ := valueField(r, "entries").([]any)
		if action == NavBack {
			index--
		} else {
			index++
		}
		if index < 0 || index >= int64(len(entries)) {
			return nil
		}
		method = "Page.navigateToHistoryEntry"
		params = map[string]any{"entryId": sessionI64(valueField(entries[index], "id"), 0)}
	case NavReload:
		method = "Page.reload"
	case NavStop:
		method = "Page.stopLoading"
	default:
		return &LiveError{Kind: LiveInvalid, Message: "invalid navigation action"}
	}
	_, e := s.process.Conn.CallOptional(ctx, method, params, &s.sid)
	return CDPLive(e)
}
func sessionNumber(v any, fallback float64) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case json.Number:
		f, e := n.Float64()
		if e == nil {
			return f
		}
	}
	return fallback
}
func (s *LiveSession) Resize(ctx context.Context, vp Viewport) error {
	vp = vp.Clamped()
	if _, e := s.process.Conn.CallOptional(ctx, "Emulation.setDeviceMetricsOverride", MetricsParams(vp), &s.sid); e != nil {
		return CDPLive(e)
	}
	s.mu.Lock()
	s.inner.viewport = vp
	s.mu.Unlock()
	s.restartScreencast()
	s.BroadcastState()
	return nil
}
func (s *LiveSession) Screenshot(ctx context.Context, request ScreenshotRequest) (Screenshot, error) {
	var clip *Clip
	switch request.Mode {
	case ScreenshotFullPage:
		r, e := sessionCall(ctx, s.process.Conn, "Page.getLayoutMetrics", orderedjson.New(), &s.sid, CDPCallTimeout)
		if e != nil {
			return Screenshot{}, e
		}
		size := valueField(r, "cssContentSize")
		if _, ok := size.(*orderedjson.Object); !ok {
			if _, ok = size.(map[string]any); !ok {
				size = valueField(r, "contentSize")
			}
		}
		clip = &Clip{Width: sessionNumber(valueField(size, "width"), 1280), Height: sessionNumber(valueField(size, "height"), 800)}
	case ScreenshotElement:
		selector := ""
		if request.Selector != nil {
			selector = strings.TrimSpace(*request.Selector)
		}
		if selector == "" {
			return Screenshot{}, &LiveError{Kind: LiveInvalid, Message: "selector is required for an element screenshot"}
		}
		if len(selector) > 1000 {
			return Screenshot{}, &LiveError{Kind: LiveInvalid, Message: "selector too long"}
		}
		r, e := sessionCall(ctx, s.process.Conn, "Runtime.evaluate", map[string]any{"expression": ElementBoxExpr(selector), "returnByValue": true}, &s.sid, CDPCallTimeout)
		if e != nil {
			return Screenshot{}, e
		}
		box := valueField(valueField(r, "result"), "value")
		if box == nil {
			return Screenshot{}, &LiveError{Kind: LiveNotFound}
		}
		clip = &Clip{X: sessionNumber(valueField(box, "x"), 0), Y: sessionNumber(valueField(box, "y"), 0), Width: sessionNumber(valueField(box, "w"), 1), Height: sessionNumber(valueField(box, "h"), 1)}
	}
	format := request.Format
	if format == "" {
		format = ImagePNG
	}
	r, e := sessionCall(ctx, s.process.Conn, "Page.captureScreenshot", ScreenshotParams(format, request.Quality, clip), &s.sid, 60*time.Second)
	if e != nil {
		return Screenshot{}, e
	}
	data, _ := valueField(r, "data").(string)
	bytes, e := decodeLiveBase64(data)
	if e != nil {
		return Screenshot{}, &LiveError{Kind: LiveEngine, Message: "bad screenshot data: " + e.Error(), Cause: e}
	}
	s.mu.Lock()
	url := s.inner.url
	s.mu.Unlock()
	return Screenshot{Bytes: bytes, MIME: format.MIME(), URL: url}, nil
}

func (s *LiveSession) startWork(work func()) bool {
	s.workMu.Lock()
	defer s.workMu.Unlock()
	if s.closed.Load() {
		return false
	}
	s.workWG.Add(1)
	go func() { defer s.workWG.Done(); work() }()
	return true
}
func (s *LiveSession) HandleClient(ctx context.Context, id uint64, message ClientMsg) {
	if message.Type == "ack" {
		s.onAck(id, message.Seq)
		return
	}
	s.viewMu.Lock()
	viewer := s.viewers[id]
	if viewer == nil {
		s.viewMu.Unlock()
		return
	}
	user, allowed := viewer.user, viewer.canDrive
	first := !allowed && !viewer.warned
	if first {
		viewer.warned = true
	}
	s.viewMu.Unlock()
	if !allowed {
		if first {
			s.sendTo(id, ErrorMsg("forbidden", "you can watch this session but not drive it"))
		}
		return
	}
	s.touch()
	if message.Type == "control" {
		s.Control(user, ControlAction(message.Action))
		return
	}
	s.mu.Lock()
	changed, e := s.inner.control.HumanInput(user)
	s.mu.Unlock()
	if e != nil {
		s.sendTo(id, ErrorMsg("not_driver", "the agent is driving — take over first"))
		return
	}
	if changed {
		s.BroadcastState()
	}
	if e = s.DispatchInput(ctx, message); e != nil {
		code := "input_failed"
		if le, ok := e.(*LiveError); ok && (le.Kind == LiveBlocked || le.Kind == LiveInvalid) {
			code = "nav_failed"
		}
		s.sendTo(id, ErrorMsg(code, e.Error()))
	}
}
func (s *LiveSession) DispatchInput(ctx context.Context, m ClientMsg) error {
	var command InputCommand
	switch m.Type {
	case "ack", "control":
		return nil
	case "mouse":
		move := m.Action == "move"
		if move && !s.moveDue() {
			return nil
		}
		command = Mouse(MouseAction(m.Action), m.X, m.Y, m.Button, m.Buttons, m.ClickCount, m.DeltaX, m.DeltaY, m.Modifiers)
		if _, e := s.process.Conn.CallOptionalWithTimeout(ctx, command.Method, command.Params, &s.sid, InputTimeout); e != nil {
			return CDPLive(e)
		}
		if move {
			s.maybeProbeCursor(m.X, m.Y)
		}
		return nil
	case "key":
		command = Key(KeyAction(m.Action), m.Key, m.Code, m.OptionalText, m.KeyCode, m.Location, m.Repeat, m.Modifiers)
	case "text", "paste":
		command = InsertText(m.Text)
	case "ime":
		command = IMEComposition(m.Text, m.SelectionStart, m.SelectionEnd)
	case "nav":
		return s.Navigate(ctx, NavAction(m.Action), m.URL)
	case "resize":
		scale := 1.0
		if m.DeviceScaleFactor != nil {
			scale = *m.DeviceScaleFactor
		}
		return s.Resize(ctx, Viewport{Width: m.Width, Height: m.Height, DeviceScaleFactor: scale})
	case "dialog":
		params := map[string]any{"accept": m.Accept}
		if m.PromptText != nil {
			params["promptText"] = capChars(*m.PromptText, 10000)
		}
		s.mu.Lock()
		s.inner.dialogSeq++
		s.mu.Unlock()
		command = InputCommand{Method: "Page.handleJavaScriptDialog", Params: params}
	default:
		return &LiveError{Kind: LiveInvalid, Message: "invalid input frame"}
	}
	_, e := s.process.Conn.CallOptionalWithTimeout(ctx, command.Method, command.Params, &s.sid, InputTimeout)
	return CDPLive(e)
}
func (s *LiveSession) moveDue() bool {
	now := s.options.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.inner.lastMove.IsZero() && now.Sub(s.inner.lastMove) < MoveCoalesce {
		return false
	}
	s.inner.lastMove = now
	return true
}
func (s *LiveSession) maybeProbeCursor(x, y float64) {
	now := s.options.Now()
	s.mu.Lock()
	if !s.inner.lastProbe.IsZero() && now.Sub(s.inner.lastProbe) < CursorProbeEvery {
		s.mu.Unlock()
		return
	}
	s.inner.lastProbe = now
	s.mu.Unlock()
	s.startWork(func() {
		r, e := sessionCall(s.ctx, s.process.Conn, "Runtime.evaluate", map[string]any{"expression": CursorProbeExpr(x, y), "returnByValue": true}, &s.sid, time.Second)
		if e != nil {
			return
		}
		css, _ := valueField(valueField(r, "result"), "value").(string)
		cursor := NormalizeCursor(css)
		s.mu.Lock()
		changed := s.inner.cursor != cursor
		s.inner.cursor = cursor
		s.mu.Unlock()
		if changed {
			s.broadcast(ServerMsg{Type: "cursor", Cursor: cursor})
		}
	})
}
func sessionI64(v any, fallback int64) int64 {
	if n, ok := v.(json.Number); ok {
		if value, e := n.Int64(); e == nil {
			return value
		}
	}
	return fallback
}
func sessionU32(v float64) uint32 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}
func (s *LiveSession) onFrame(params any) {
	sid, ok := valueField(params, "sessionId").(json.Number)
	if !ok {
		return
	}
	sc, e := sid.Int64()
	if e != nil {
		return
	}
	raw, _ := valueField(params, "data").(string)
	bytes, e := decodeLiveBase64(raw)
	if e != nil {
		s.ackChrome(sc)
		return
	}
	md := valueField(params, "metadata")
	f := func(key string) float64 { return sessionNumber(valueField(md, key), 0) }
	width, height, ok := JPEGSize(bytes)
	if !ok {
		width, height = sessionU32(f("deviceWidth")), sessionU32(f("deviceHeight"))
	}
	seq := s.frameSeq.Add(1)
	frame := EncodeFrame(FrameHeader{Seq: seq, Mime: "image/jpeg", Width: width, Height: height, DeviceWidth: f("deviceWidth"), DeviceHeight: f("deviceHeight"), PageScaleFactor: sessionNumber(valueField(md, "pageScaleFactor"), 1), OffsetTop: f("offsetTop"), ScrollX: f("scrollOffsetX"), ScrollY: f("scrollOffsetY"), Timestamp: f("timestamp")}, bytes)
	now := s.options.Now()
	none, capacity := true, false
	s.viewMu.Lock()
	for id, v := range s.viewers {
		none = false
		if item, send := v.flow.Offer(seq, frame, now); send {
			select {
			case v.queue <- ViewerOut{Frame: item}:
			default:
				close(v.queue)
				delete(s.viewers, id)
				continue
			}
		}
		if v.flow.HasCapacity() {
			capacity = true
		}
	}
	s.viewMu.Unlock()
	if none || capacity {
		s.ackChrome(sc)
	} else {
		s.mu.Lock()
		s.inner.pendingAck = &sc
		s.mu.Unlock()
	}
}
func (s *LiveSession) onAck(id, seq uint64) {
	now := s.options.Now()
	var sample *float64
	var sent, dropped uint64
	observed := false
	s.viewMu.Lock()
	if v := s.viewers[id]; v != nil {
		if frame, ok := v.flow.Ack(seq, now); ok {
			select {
			case v.queue <- ViewerOut{Frame: frame}:
			default:
				close(v.queue)
				delete(s.viewers, id)
			}
		}
		sample = v.flow.RTTMillis()
		sent, dropped = v.flow.TakeCounters()
		observed = true
	}
	s.viewMu.Unlock()
	s.mu.Lock()
	if observed {
		s.inner.adaptive.Observe(sample, sent, dropped)
	}
	pending := s.inner.pendingAck
	s.inner.pendingAck = nil
	_, changed := s.inner.adaptive.Decide(now)
	s.mu.Unlock()
	if pending != nil {
		s.ackChrome(*pending)
	}
	if changed {
		s.restartScreencast()
	}
}
func (s *LiveSession) refreshHistory() {
	seq := s.historySeq.Add(1)
	r, e := sessionCall(s.ctx, s.process.Conn, "Page.getNavigationHistory", orderedjson.New(), &s.sid, CDPCallTimeout)
	if e != nil {
		return
	}
	rawIndex := valueField(r, "currentIndex")
	index := sessionI64(rawIndex, 0)
	entries, _ := valueField(r, "entries").([]any)
	count := int64(len(entries))
	back, forward := index > 0, index+1 < count
	if project := s.options.ProjectHistory; project != nil && sessionI64(rawIndex, -1) >= 0 && index < count {
		if projectedBack, projectedForward, ok := project(s.ctx, index, count); ok {
			back, forward = projectedBack, projectedForward
		}
	}
	s.mu.Lock()
	if seq < s.inner.historyApplied || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.inner.historyApplied = seq
	changed := s.inner.back != back || s.inner.forward != forward
	s.inner.back, s.inner.forward = back, forward
	s.mu.Unlock()
	if changed {
		s.BroadcastState()
	}
}
func (s *LiveSession) audit(action string, user *string, detail map[string]any) {
	detail["workspace_id"] = s.WorkspaceID
	detail["profile"] = s.Profile
	if user == nil {
		owner := s.OwnerID
		user = &owner
	}
	entry := LiveAudit{Action: action, UserID: user, Target: s.TabID, Detail: detail}
	// The process guard worker may complete an approval denial after session
	// teardown. It still owns that call: record its audit inline rather than
	// admitting another session worker after Close has begun joining workers.
	if !s.startWork(func() { s.hooks.Audit(context.Background(), entry) }) {
		s.hooks.Audit(context.Background(), entry)
	}
}
func (s *LiveSession) OnTargetInfo(title, url string) {
	s.mu.Lock()
	changed := s.inner.title != title || (url != "" && s.inner.url != url)
	if changed {
		s.inner.title = capChars(title, 500)
		if url != "" {
			s.inner.url = url
		}
	}
	s.mu.Unlock()
	if changed {
		s.BroadcastState()
	}
}
func (s *LiveSession) OnTargetGone(crashed bool) {
	s.mu.Lock()
	first := s.inner.state == SessionStarting || s.inner.state == SessionReady
	if first {
		if crashed {
			s.inner.state = SessionCrashed
		} else {
			s.inner.state = SessionClosed
		}
	}
	s.mu.Unlock()
	if !first {
		return
	}
	s.BroadcastState()
	reason := "closed"
	if crashed {
		reason = "crashed"
	}
	s.broadcast(ServerMsg{Type: "closed", Reason: reason})
	s.clearViewers()
	s.hooks.SessionChanged(s.Info())
}
func (s *LiveSession) clearViewers() {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	for id, v := range s.viewers {
		close(v.queue)
		delete(s.viewers, id)
	}
}
func (s *LiveSession) eventLoop() {
	defer close(s.eventDone)
	for {
		event, e := s.events.Next(s.ctx)
		if e != nil {
			return
		}
		if event.Method == "Fetch.requestPaused" {
			s.process.OnPaused(event)
			continue
		}
		s.onEvent(event)
		event.Release()
	}
}
func (s *LiveSession) onEvent(event *CDPEvent) {
	p, e := orderedjson.Decode(event.Params)
	if e != nil {
		return
	}
	switch event.Method {
	case "Page.screencastFrame":
		s.onFrame(p)
	case "Page.frameNavigated":
		frame := valueField(p, "frame")
		if _, child := valueField(frame, "parentId").(string); child {
			return
		}
		url, _ := valueField(frame, "url").(string)
		s.mu.Lock()
		s.inner.url = url
		driver := s.inner.control.Kind()
		user := s.inner.control.HumanUser()
		s.mu.Unlock()
		s.BroadcastState()
		if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
			s.audit("browser.live.navigate", user, map[string]any{"host": HostOf(url), "driver": string(driver)})
		}
		s.startWork(s.refreshHistory)
	case "Page.navigatedWithinDocument":
		if frame, _ := valueField(p, "frameId").(string); frame != s.targetID {
			return
		}
		if url, ok := valueField(p, "url").(string); ok {
			s.mu.Lock()
			s.inner.url = url
			s.mu.Unlock()
		}
		s.BroadcastState()
		s.startWork(s.refreshHistory)
	case "Page.frameStartedLoading", "Page.frameStoppedLoading":
		if frame, _ := valueField(p, "frameId").(string); frame != s.targetID {
			return
		}
		loading := event.Method == "Page.frameStartedLoading"
		s.mu.Lock()
		changed := s.inner.loading != loading
		s.inner.loading = loading
		s.mu.Unlock()
		if changed {
			s.BroadcastState()
		}
	case "Page.javascriptDialogOpening":
		s.mu.Lock()
		s.inner.dialogSeq++
		seq := s.inner.dialogSeq
		s.mu.Unlock()
		kind, ok := valueField(p, "type").(string)
		if !ok {
			kind = "alert"
		}
		message, _ := valueField(p, "message").(string)
		prompt, _ := valueField(p, "defaultPrompt").(string)
		url, _ := valueField(p, "url").(string)
		s.broadcast(ServerMsg{Type: "dialog", DialogType: kind, Message: capChars(message, 4000), DefaultPrompt: prompt, URL: url})
		s.startWork(func() {
			select {
			case <-s.ctx.Done():
				return
			case <-s.options.After(DialogAutoDismiss):
			}
			s.mu.Lock()
			still := s.inner.dialogSeq == seq
			s.mu.Unlock()
			if still {
				_, _ = s.process.Conn.CallOptional(s.ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": false}, &s.sid)
			}
		})
	case "Page.javascriptDialogClosed":
		s.mu.Lock()
		s.inner.dialogSeq++
		s.mu.Unlock()
	case "Page.fileChooserOpened":
		s.broadcast(ErrorMsg("input_failed", "file uploads aren't supported in the remote live view yet"))
	case "Inspector.targetCrashed":
		s.OnTargetGone(true)
	}
}
func (s *LiveSession) HoldOutward(parent context.Context, request Paused, via *string) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	defer cancel()
	quality := uint8(70)
	shot, e := s.Screenshot(ctx, ScreenshotRequest{Mode: ScreenshotViewport, Format: ImageJPEG, Quality: &quality})
	var screenshotPath *string
	if e == nil {
		screenshotPath = s.storeApprovalShot(shot.Bytes)
	}
	s.mu.Lock()
	url, title := s.inner.url, s.inner.title
	s.mu.Unlock()
	action := OutwardAction{WorkspaceID: s.WorkspaceID, TabID: s.TabID, OwnerID: s.OwnerID, PageOrigin: DisplayOrigin(url), PageTitle: title, Method: request.Method, TargetHost: HostOf(request.URL), ScreenshotPath: screenshotPath}
	approved := false
	id, e := s.hooks.RequestApproval(ctx, action)
	if e == nil {
		s.broadcast(ServerMsg{Type: "approval", ApprovalID: id, Status: "pending", Title: action.Title()})
		decision := s.hooks.AwaitApproval(ctx, id, OutwardApprovalTimeout)
		approved = decision != nil && *decision && s.IsLive()
		status := "denied"
		if approved {
			status = "approved"
		}
		s.broadcast(ServerMsg{Type: "approval", ApprovalID: id, Status: status, Title: action.Title()})
	} else {
		s.broadcast(ErrorMsg("input_failed", "an outward action needs approval, but the approval queue is unavailable"))
	}
	method := "Fetch.failRequest"
	params := map[string]any{"requestId": request.RequestID, "errorReason": "BlockedByClient"}
	if approved {
		method = "Fetch.continueRequest"
		delete(params, "errorReason")
	}
	s.process.Conn.SendOptional(method, params, via)
	s.audit("browser.live.outward", nil, map[string]any{"method": action.Method, "host": action.TargetHost, "approved": approved, "driver": "agent"})
}
func (s *LiveSession) storeApprovalShot(bytes []byte) *string {
	dir := transcript.JoinPath(s.dataDir, "browser", "approvals")
	if os.MkdirAll(dir, 0777) != nil {
		return nil
	}
	RestrictDir(dir)
	path := transcript.JoinPath(dir, fmt.Sprintf("%s-%d.jpg", SafeSegment(s.TabID), s.options.Now().UnixMilli()))
	if os.WriteFile(path, bytes, 0666) != nil {
		return nil
	}
	return &path
}

// Close keeps a cleanup owner alive even when a request deadline expires. The
// runtime can retain this session until CloseDone closes, then release it.
func (s *LiveSession) Close(ctx context.Context, reason string) {
	if s.closed.CompareAndSwap(false, true) {
		go s.closeOwned(reason)
	}
	select {
	case <-s.closeDone:
	case <-ctx.Done():
	}
}
func (s *LiveSession) CloseDone() <-chan struct{} { return s.closeDone }
func (s *LiveSession) closeOwned(reason string) {
	defer close(s.closeDone)
	s.mu.Lock()
	if s.inner.state != SessionCrashed {
		s.inner.state = SessionClosed
	}
	s.mu.Unlock()
	s.broadcast(ServerMsg{Type: "closed", Reason: reason})
	s.clearViewers()
	s.cancel()
	conn := s.process.Conn
	if !conn.IsClosed() {
		conn.SendOptional("Page.stopScreencast", orderedjson.New(), &s.sid)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = conn.CallOptionalWithTimeout(ctx, "Target.closeTarget", map[string]any{"targetId": s.targetID}, nil, 5*time.Second)
		cancel()
		if s.contextID != nil {
			ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = conn.CallOptionalWithTimeout(ctx, "Target.disposeBrowserContext", map[string]any{"browserContextId": *s.contextID}, nil, 5*time.Second)
			cancel()
		}
	}
	conn.Unroute(s.sid)
	s.events.Close()
	if s.unregister != nil {
		s.unregister()
	}
	<-s.eventDone
	s.workMu.Lock()
	s.workMu.Unlock()
	s.workWG.Wait()
	s.hooks.SessionChanged(s.Info())
}

type ViewerHandle struct {
	ID      uint64
	queue   <-chan ViewerOut
	session *LiveSession
	once    sync.Once
}

func (v *ViewerHandle) Recv(ctx context.Context) (ViewerOut, bool) {
	select {
	case output, ok := <-v.queue:
		return output, ok
	case <-ctx.Done():
		return ViewerOut{}, false
	}
}
func (v *ViewerHandle) Handle(ctx context.Context, message ClientMsg) {
	v.session.HandleClient(ctx, v.ID, message)
}
func (v *ViewerHandle) SetCanDrive(allowed bool) {
	v.session.viewMu.Lock()
	defer v.session.viewMu.Unlock()
	if viewer := v.session.viewers[v.ID]; viewer != nil {
		viewer.canDrive = allowed
	}
}
func (v *ViewerHandle) Session() *LiveSession { return v.session }
func (v *ViewerHandle) Close()                { v.once.Do(func() { v.session.detach(v.ID) }) }
