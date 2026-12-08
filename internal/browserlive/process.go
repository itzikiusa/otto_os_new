package browserlive

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/sys/unix"
	"math"
	"os"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type SessionSink interface {
	AgentDrives() bool
	HoldOutward(context.Context, Paused, *string)
	OnTargetInfo(title, url string)
	OnTargetGone(crashed bool)
	NotifyBlocked(host string)
	NotifyPopup(url string)
	DownloadsDir() string
	ContextID() *string
	NotifyDownload(status, filename string, bytes *uint64)
}
type ProcessOptions struct {
	Launch     func(context.Context, LaunchSpec) (*Launched, error)
	CheckURL   func(context.Context, string) bool
	Now        func() time.Time
	Quarantine func(context.Context, string)
	After      func(time.Duration) <-chan time.Time
	// Version is the selected pin's provenance. Version exposed by the process
	// itself comes from Browser.getVersion, as in the source.
	Version string
}
type processTarget struct {
	sink       SessionSink
	generation uint64
}
type processDownload struct {
	targetID      string
	generation    uint64
	filename, dir string
	contextID     *string
}

type ChromeProcess struct {
	Conn           *CDPConn
	Key            ProcessKey
	Build          ChromeBuild
	Version        string
	Headed         bool
	BrowserFetch   bool
	DownloadPolicy DownloadPolicy
	DownloadsDir   string
	child          ChromeChild
	opts           ProcessOptions
	mu             sync.Mutex
	targets        map[string]processTarget
	popups         map[string]string
	downloads      map[string]processDownload
	nextTarget     uint64
	emptySince     *time.Time
	verdicts       *VerdictCache
	guardSlots     chan struct{}
	dead           atomic.Bool
	ctx            context.Context
	cancel         context.CancelFunc
	loopWG         sync.WaitGroup
	workMu         sync.Mutex
	workClosing    bool
	workWG         sync.WaitGroup
	shutdownOnce   sync.Once
	shutdownDone   chan struct{}
}

func StartChromeProcess(ctx context.Context, key ProcessKey, spec LaunchSpec, policy DownloadPolicy, downloadsDir string, opts ProcessOptions) (*ChromeProcess, error) {
	if opts.Launch == nil {
		opts.Launch = LaunchChrome
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.After == nil {
		opts.After = time.After
	}
	if opts.Quarantine == nil {
		opts.Quarantine = func(ctx context.Context, path string) {
			_ = os.Chmod(path, 0600)
			value := fmt.Sprintf("0081;%x;Otto;", uint64(opts.Now().Unix()))
			_ = unix.Setxattr(path, "com.apple.quarantine", []byte(value), 0)
		}
	}
	if key.Ephemeral {
		_ = os.RemoveAll(spec.UserDataDir)
	}
	launched, e := opts.Launch(ctx, spec)
	if e != nil {
		return nil, &LiveError{Kind: LiveEngine, Message: "launch chromium: " + e.Error(), Cause: e}
	}
	version, fetch, e := setupChromeProcess(ctx, launched.Conn, policy, downloadsDir)
	if e != nil {
		owner := beginFailedProcessCleanup(launched)
		return nil, &processSetupFailure{cause: e, owner: owner}
	}
	now := opts.Now()
	pctx, cancel := context.WithCancel(context.Background())
	p := &ChromeProcess{Conn: launched.Conn, Key: key, Build: spec.Build, Version: version, Headed: spec.Headed, BrowserFetch: fetch, DownloadPolicy: policy, DownloadsDir: downloadsDir, child: launched.Child, opts: opts, targets: make(map[string]processTarget), popups: make(map[string]string), downloads: make(map[string]processDownload), emptySince: &now, verdicts: NewVerdictCache(opts.CheckURL), guardSlots: make(chan struct{}, GuardSlots), ctx: pctx, cancel: cancel, shutdownDone: make(chan struct{})}
	p.loopWG.Add(1)
	go p.eventLoop(launched.BrowserEvents)
	return p, nil
}
func setupChromeProcess(ctx context.Context, conn *CDPConn, policy DownloadPolicy, dir string) (string, bool, error) {
	raw, e := conn.CallOptionalWithTimeout(ctx, "Browser.getVersion", orderedjson.New(), nil, 20*time.Second)
	if e != nil {
		return "", false, &LiveError{Kind: LiveEngine, Message: "chromium did not answer on the CDP pipe: " + e.Error(), Cause: e}
	}
	v, _ := orderedjson.Decode(raw)
	product, _ := valueField(v, "product").(string)
	version := product
	if parts := strings.Split(product, "/"); len(parts) > 1 {
		version = parts[1]
	}
	if _, e = conn.CallOptional(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); e != nil {
		return "", false, &LiveError{Kind: LiveEngine, Message: "Target.setDiscoverTargets: " + e.Error(), Cause: e}
	}
	_, e = conn.CallOptional(ctx, "Fetch.enable", map[string]any{"patterns": []any{map[string]any{"urlPattern": "*", "requestStage": "Request"}}}, nil)
	browserFetch := e == nil
	if _, e = conn.CallOptional(ctx, "Browser.setDownloadBehavior", DownloadBehavior(policy, dir, nil), nil); e != nil {
		return "", false, &LiveError{Kind: LiveEngine, Message: "Browser.setDownloadBehavior: " + e.Error(), Cause: e}
	}
	return version, browserFetch, nil
}
func (p *ChromeProcess) IsDead() bool                    { return p.dead.Load() || p.Conn.IsClosed() }
func (p *ChromeProcess) AgentRequiresInterception() bool { return !p.BrowserFetch }
func (p *ChromeProcess) MarkUsed()                       { p.mu.Lock(); p.emptySince = nil; p.mu.Unlock() }
func (p *ChromeProcess) Register(targetID string, sink SessionSink) func() {
	p.mu.Lock()
	if p.dead.Load() {
		p.mu.Unlock()
		return func() {}
	}
	p.nextTarget++
	gen := p.nextTarget
	p.targets[targetID] = processTarget{sink, gen}
	p.emptySince = nil
	p.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { p.unregister(targetID, &gen) }) }
}
func (p *ChromeProcess) Unregister(targetID string) { p.unregister(targetID, nil) }
func (p *ChromeProcess) unregister(targetID string, gen *uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t, ok := p.targets[targetID]; ok && (gen == nil || t.generation == *gen) {
		delete(p.targets, targetID)
	}
	if len(p.targets) == 0 {
		now := p.opts.Now()
		p.emptySince = &now
	}
}
func (p *ChromeProcess) EmptyFor(now time.Time) *time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.emptySince == nil {
		return nil
	}
	d := max(time.Duration(0), now.Sub(*p.emptySince))
	return &d
}
func (p *ChromeProcess) SessionCount() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.targets) }
func (p *ChromeProcess) session(targetID string) SessionSink {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.targets[targetID].sink
}
func (p *ChromeProcess) sessionRegistration(targetID string) (SessionSink, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.targets[targetID]
	return t.sink, t.generation
}
func (p *ChromeProcess) onlySession() (string, SessionSink, uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.targets) != 1 {
		return "", nil, 0
	}
	for id, t := range p.targets {
		return id, t.sink, t.generation
	}
	return "", nil, 0
}
func eventSession(ev *CDPEvent) *string {
	if !ev.SessionPresent {
		return nil
	}
	s := ev.SessionID
	return &s
}

// OnPaused retains the transport event's byte charge until its worker exits.
// A fresh positive safe-method cache hit is synchronous, so a buffered resource
// burst never consumes guard workers merely because they have not run yet.
func (p *ChromeProcess) OnPaused(ev *CDPEvent) {
	req, ok := ParsePaused(ev.Params)
	if !ok {
		ev.Release()
		return
	}
	via := eventSession(ev)
	if !IsOutwardMethod(req.Method) {
		if allowed, ok := p.verdicts.Get(OriginKey(req.URL), p.opts.Now()); ok && allowed {
			p.Conn.SendOptional("Fetch.continueRequest", map[string]any{"requestId": req.RequestID}, via)
			ev.Release()
			return
		}
	}
	select {
	case p.guardSlots <- struct{}{}:
	default:
		p.Conn.SendOptional("Fetch.failRequest", map[string]any{"requestId": req.RequestID, "errorReason": "BlockedByClient"}, via)
		ev.Release()
		return
	}
	if !p.startWork(func() { defer ev.Release(); defer func() { <-p.guardSlots }(); p.resolvePaused(req, via) }) {
		<-p.guardSlots
		ev.Release()
	}
}
func (p *ChromeProcess) resolvePaused(req Paused, via *string) {
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	allowed := p.verdicts.Vet(ctx, req.URL)
	if ctx.Err() != nil {
		allowed = false
	}
	if p.ctx.Err() != nil || p.Conn.IsClosed() {
		return
	}
	var sink SessionSink
	if req.FrameID != nil {
		sink = p.session(*req.FrameID)
	}
	agent := sink != nil && sink.AgentDrives()
	switch Decide(allowed, req, sink != nil, agent).Kind {
	case Continue:
		p.Conn.SendOptional("Fetch.continueRequest", map[string]any{"requestId": req.RequestID}, via)
	case Fail:
		p.Conn.SendOptional("Fetch.failRequest", map[string]any{"requestId": req.RequestID, "errorReason": "BlockedByClient"}, via)
		if req.IsDocument() && sink != nil {
			sink.NotifyBlocked(HostOf(req.URL))
		}
	case HoldOutward:
		if sink != nil {
			sink.HoldOutward(p.ctx, req, via)
		} else {
			p.Conn.SendOptional("Fetch.continueRequest", map[string]any{"requestId": req.RequestID}, via)
		}
	}
}
func (p *ChromeProcess) OnBrowserEvent(ev *CDPEvent) {
	if ev.Method == "Fetch.requestPaused" {
		p.OnPaused(ev)
		return
	}
	defer ev.Release()
	v, e := orderedjson.Decode(ev.Params)
	if e != nil {
		return
	}
	str := func(o any, k string) string { s, _ := valueField(o, k).(string); return s }
	switch ev.Method {
	case "Target.targetInfoChanged":
		info := valueField(v, "targetInfo")
		id, url := str(info, "targetId"), str(info, "url")
		p.mu.Lock()
		_, popup := p.popups[id]
		p.mu.Unlock()
		if popup {
			if IsWebURL(url) {
				p.closePopup(id, &url)
			}
			return
		}
		if s := p.session(id); s != nil {
			s.OnTargetInfo(str(info, "title"), url)
		}
	case "Target.targetCreated":
		info := valueField(v, "targetInfo")
		id, opener := str(info, "targetId"), str(info, "openerId")
		if str(info, "type") == "page" && opener != "" && p.session(opener) != nil {
			p.mu.Lock()
			p.popups[id] = opener
			p.mu.Unlock()
			url := str(info, "url")
			if IsWebURL(url) {
				p.closePopup(id, &url)
			} else {
				p.startWork(func() {
					select {
					case <-p.opts.After(3 * time.Second):
						p.closePopup(id, nil)
					case <-p.ctx.Done():
					}
				})
			}
		}
	case "Target.targetDestroyed":
		id := str(v, "targetId")
		p.mu.Lock()
		delete(p.popups, id)
		p.mu.Unlock()
		if s, gen := p.sessionRegistration(id); s != nil {
			s.OnTargetGone(false)
			p.unregister(id, &gen)
		}
	case "Target.targetCrashed":
		id := str(v, "targetId")
		if s, gen := p.sessionRegistration(id); s != nil {
			s.OnTargetGone(true)
			p.unregister(id, &gen)
		}
	case "Browser.downloadWillBegin":
		p.onDownloadBegin(v)
	case "Browser.downloadProgress":
		p.onDownloadProgress(v)
	}
}
func (p *ChromeProcess) closePopup(id string, url *string) {
	p.mu.Lock()
	opener, ok := p.popups[id]
	if ok {
		delete(p.popups, id)
	}
	p.mu.Unlock()
	if !ok {
		return
	}
	p.Conn.SendOptional("Target.closeTarget", map[string]any{"targetId": id}, nil)
	if url != nil {
		if s := p.session(opener); s != nil {
			s.NotifyPopup(*url)
		}
	}
}
func processString(v any, key string) string { s, _ := valueField(v, key).(string); return s }
func (p *ChromeProcess) onDownloadBegin(v any) {
	guid := processString(v, "guid")
	if guid == "" {
		return
	}
	name, ok := valueField(v, "suggestedFilename").(string)
	if !ok {
		name = "download"
	}
	filename := SanitizeFilename(name)
	target := processString(v, "frameId")
	sink, gen := p.sessionRegistration(target)
	if sink == nil {
		target, sink, gen = p.onlySession()
	}
	dir := p.DownloadsDir
	var contextID *string
	if sink != nil {
		dir = sink.DownloadsDir()
		contextID = sink.ContextID()
		if contextID != nil {
			copy := *contextID
			contextID = &copy
		}
	}
	if p.DownloadPolicy == DownloadBlock {
		if sink != nil {
			sink.NotifyDownload("blocked", filename, nil)
		}
		return
	}
	p.mu.Lock()
	p.downloads[guid] = processDownload{target, gen, filename, dir, contextID}
	p.mu.Unlock()
}
func processU64(v any) uint64 {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case json.Number:
		f, _ = n.Float64()
	default:
		return 0
	}
	if math.IsNaN(f) || f <= 0 {
		return 0
	}
	if f >= float64(^uint64(0)) {
		return ^uint64(0)
	}
	return uint64(f)
}
func (p *ChromeProcess) onDownloadProgress(v any) {
	guid, state := processString(v, "guid"), processString(v, "state")
	received := processU64(valueField(v, "receivedBytes"))
	if state != "completed" && state != "canceled" && !(state == "inProgress" && received > MaxDownloadBytes) {
		return
	}
	p.mu.Lock()
	info, ok := p.downloads[guid]
	delete(p.downloads, guid)
	p.mu.Unlock()
	if !ok {
		return
	}
	sink, gen := p.sessionRegistration(info.targetID)
	if gen != info.generation {
		sink = nil
	}
	switch state {
	case "inProgress":
		params := orderedjson.New()
		params.Set("guid", guid)
		if info.contextID != nil {
			params.Set("browserContextId", *info.contextID)
		}
		p.Conn.SendOptional("Browser.cancelDownload", params, nil)
		if sink != nil {
			sink.NotifyDownload("blocked", info.filename, &received)
		}
	case "completed":
		path := transcript.JoinPath(info.dir, guid)
		meta := transcript.JoinPath(info.dir, guid+".json")
		p.startWork(func() {
			p.opts.Quarantine(p.ctx, path)
			saved, _ := chronotime.FromTime(p.opts.Now())
			o := orderedjson.New()
			o.Set("filename", info.filename)
			o.Set("bytes", received)
			o.Set("saved_at", saved.String())
			b, e := orderedjson.Marshal(o)
			if e == nil {
				_ = os.WriteFile(meta, b, 0666)
			}
		})
		if sink != nil {
			sink.NotifyDownload("quarantined", info.filename, &received)
		}
	}
}
func (p *ChromeProcess) onExit() {
	p.dead.Store(true)
	p.mu.Lock()
	sinks := make([]SessionSink, 0, len(p.targets))
	for _, t := range p.targets {
		sinks = append(sinks, t.sink)
	}
	p.targets = make(map[string]processTarget)
	p.popups = make(map[string]string)
	p.downloads = make(map[string]processDownload)
	now := p.opts.Now()
	p.emptySince = &now
	p.mu.Unlock()
	for _, s := range sinks {
		s.OnTargetGone(true)
	}
}
func (p *ChromeProcess) eventLoop(events *EventStream) {
	defer p.loopWG.Done()
	for {
		ev, e := events.Next(p.ctx)
		if e != nil {
			break
		}
		p.OnBrowserEvent(ev)
	}
	if !p.dead.Load() {
		p.onExit()
		p.cancel()
		// The same retained cleanup owner handles spontaneous and explicit exits.
		// It never waits for this event loop from inside the event-loop goroutine.
		p.beginShutdown(false)
	}
}
func (p *ChromeProcess) beginShutdown(graceful bool) {
	p.shutdownOnce.Do(func() {
		p.dead.Store(true)
		go func() {
			defer close(p.shutdownDone)
			if graceful {
				call, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_, _ = p.Conn.CallOptionalWithTimeout(call, "Browser.close", orderedjson.New(), nil, 3*time.Second)
				cancel()
				if !p.waitChild(3 * time.Second) {
					_ = p.child.Kill()
				}
			} else {
				_ = p.child.Kill()
			}
			p.cancel()
			p.Conn.Shutdown()
			if !p.waitChild(5 * time.Second) {
				// Five seconds bounds the grace period, never the cleanup ownership.
				<-p.child.Done()
				_ = p.child.Wait(context.Background())
			}
			// Closing the descriptors is distinct from joining both transport workers.
			_ = p.Conn.Close(context.Background())
			p.loopWG.Wait()
			p.workMu.Lock()
			p.workClosing = true
			p.workMu.Unlock()
			p.workWG.Wait()
			p.mu.Lock()
			p.targets = make(map[string]processTarget)
			p.popups = make(map[string]string)
			p.downloads = make(map[string]processDownload)
			p.mu.Unlock()
		}()
	})
}
func (p *ChromeProcess) Shutdown(ctx context.Context) error {
	p.beginShutdown(true)
	select {
	case <-p.shutdownDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *ChromeProcess) Kill(ctx context.Context) error { return p.Shutdown(ctx) }

func (p *ChromeProcess) startWork(run func()) bool {
	p.workMu.Lock()
	defer p.workMu.Unlock()
	if p.workClosing {
		return false
	}
	p.workWG.Add(1)
	go func() { defer p.workWG.Done(); run() }()
	return true
}
func (p *ChromeProcess) waitChild(timeout time.Duration) bool {
	select {
	case <-p.child.Done():
		_ = p.child.Wait(context.Background())
		return true
	default:
	}
	select {
	case <-p.child.Done():
		_ = p.child.Wait(context.Background())
		return true
	case <-p.opts.After(timeout):
		return false
	}
}
