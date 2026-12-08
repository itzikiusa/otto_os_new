package insights

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/chronotime"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"time"
)

type Options struct {
	Store     *state.Store
	Events    *events.Bus
	Library   *contextengine.Library
	Manager   *sessionmanager.Manager
	Providers *meta.Registry
	Home      string
}
type Service struct {
	o               Options
	dir             string
	spaces          *workspaces.Repo
	resolver        *providerresolve.Resolver
	ctx             context.Context
	cancel          context.CancelFunc
	mu              sync.Mutex
	closed, started bool
	tasks           sync.WaitGroup
	done            chan struct{}
	owned           map[string]struct{}
	closeMu         sync.Mutex
	tickMu          sync.Mutex
	attempts        PeriodAttempts
	flight          map[Kind]bool
}

var globalActive struct {
	mu   sync.Mutex
	runs ActiveRuns
}

func NewService(parent context.Context, o Options) (*Service, error) {
	if parent == nil || o.Library == nil || o.Library.Root == "" || o.Home == "" || !o.Manager.DependenciesMatch(o.Store, o.Events) || !o.Manager.UsesProviders(o.Providers) || !o.Manager.UsesHome(o.Home) {
		return nil, core.Error{Kind: core.Invalid, Detail: "insights requires actual selected state, events, library, manager, provider registry and captured home"}
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	resolver, e := providerresolve.New(o.Store, o.Providers)
	if e != nil {
		return nil, e
	}
	dataDir := o.Library.Root
	if parent := transcript.ParentPath(dataDir); parent != nil {
		dataDir = *parent
	}
	ctx, cancel := context.WithCancel(parent)
	return &Service{o: o, dir: transcript.JoinPath(dataDir, "insights"), spaces: workspaces.New(o.Store), resolver: resolver, ctx: ctx, cancel: cancel, owned: map[string]struct{}{}, flight: map[Kind]bool{}}, nil
}
func (s *Service) Directory() string { return s.dir }
func (s *Service) UsesStore(store *state.Store) bool {
	return s != nil && store != nil && s.o.Store == store
}
func (s *Service) UsesManager(manager *sessionmanager.Manager) bool {
	return s != nil && manager != nil && s.o.Manager == manager
}
func (s *Service) admit(caller context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "insights service is shutting down"}
	}
	s.tasks.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(caller)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel(); s.tasks.Done() }, nil
}
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		s.done = make(chan struct{})
		go func() { s.tasks.Wait(); close(s.done) }()
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	ids := make([]string, 0, len(s.owned))
	for id := range s.owned {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	var errs []error
	for _, id := range ids {
		if e := s.archiveSession(ctx, id); e != nil {
			errs = append(errs, e)
		}
	}
	return errors.Join(errs...)
}
func (s *Service) archiveSession(ctx context.Context, id string) error {
	_, e := s.o.Manager.Archive(ctx, id)
	if e == nil {
		s.mu.Lock()
		delete(s.owned, id)
		s.mu.Unlock()
	}
	return e
}
func (s *Service) pickHost(ctx context.Context) (workspaces.Workspace, string, bool) {
	rows, e := s.spaces.ListUserAll(ctx)
	if e != nil {
		return workspaces.Workspace{}, "", false
	}
	for _, ws := range rows {
		if ws.Archived {
			continue
		}
		members, e := s.spaces.Members(ctx, ws.ID)
		if e != nil || len(members) == 0 {
			return workspaces.Workspace{}, "", false
		}
		return ws, members[0].UserID, true
	}
	return workspaces.Workspace{}, "", false
}
func (s *Service) runAlive(ctx context.Context, r ActiveRun) bool {
	if age, ok := pendingAge(r, chronotime.Now()); ok {
		return age < 120*time.Second
	}
	row, e := s.o.Manager.Get(ctx, r.RunID)
	if e != nil || !sessionWorking(row.Status, row.Archived, row.LastActiveAt, r.StartedAt, chronotime.Now()) {
		return false
	}
	return !runCompleted(s.dir, r)
}
func (s *Service) active(ctx context.Context) []ActiveRun {
	globalActive.mu.Lock()
	candidates := globalActive.runs.AllLive(s.dir, func(ActiveRun) bool { return true })
	globalActive.mu.Unlock()
	dead := map[string]bool{}
	for _, r := range candidates {
		if !s.runAlive(ctx, r) {
			dead[r.RunID] = true
		}
	}
	globalActive.mu.Lock()
	rows := globalActive.runs.AllLive(s.dir, func(r ActiveRun) bool { return !dead[r.RunID] })
	globalActive.mu.Unlock()
	out := []ActiveRun{}
	for _, r := range rows {
		if !strings.HasPrefix(r.RunID, pendingPrefix) {
			out = append(out, r)
		}
	}
	return out
}
func (s *Service) Active(caller context.Context) ([]ActiveRun, error) {
	ctx, done, e := s.admit(caller)
	if e != nil {
		return nil, e
	}
	defer done()
	return s.active(ctx), ctx.Err()
}
func (s *Service) Cancel(caller context.Context, id string) error {
	ctx, done, e := s.admit(caller)
	if e != nil {
		return e
	}
	defer done()
	globalActive.mu.Lock()
	run := globalActive.runs.RemoveRun(s.dir, id)
	globalActive.mu.Unlock()
	if run == nil {
		return core.Error{Kind: core.NotFound, Detail: "insights run"}
	}
	_ = s.o.Manager.KillSession(ctx, run.RunID)
	_ = s.archiveSession(ctx, run.RunID)
	if base, stem, ok := artifactStem(s.dir, run.ReportKey); ok {
		_ = markStopped(transcript.JoinPath(base, "completion-"+stem+".json"), run.RunID)
	}
	return nil
}
func (s *Service) Run(caller context.Context, kind Kind, offset int64, asOf time.Time, mode RunMode) (*string, error) {
	ctx, done, e := s.admit(caller)
	if e != nil {
		return nil, e
	}
	defer done()
	return s.run(ctx, kind, offset, asOf, mode)
}
func (s *Service) run(ctx context.Context, kind Kind, offset int64, asOf time.Time, mode RunMode) (*string, error) {
	skill, ok := s.o.Library.SkillPath("insights")
	if !ok {
		return nil, nil
	}
	if _, e := os.Stat(skill); e != nil {
		slog.Warn("insights: skill 'insights' not installed in the library — skipping run; install it from Settings → Skills")
		return nil, nil
	}
	ws, user, ok := s.pickHost(ctx)
	if !ok {
		slog.Warn("insights: no workspace/user available to host the run — skipping")
		return nil, nil
	}
	if e := os.MkdirAll(s.dir, 0777); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "prepare insights directory: " + e.Error()}
	}
	cfg := ReadConfig(s.dir)
	provider := strings.TrimSpace(cfg.Provider)
	if provider == "" {
		var e error
		provider, e = s.resolver.Resolve(ctx, &ws, nil)
		if e != nil {
			return nil, e
		}
	}
	_ = sessionmanager.NewTrustStore(s.o.Home).Ensure(provider, s.dir)
	start, end, ok := RequestedPeriod(kind, max(0, offset), asOf)
	if !ok {
		return nil, core.Error{Kind: core.Invalid, Detail: "report offset is out of range"}
	}
	key := PeriodKey(kind, start, end)
	for _, r := range s.active(ctx) {
		if r.ReportKey == key {
			return strptr(r.RunID), nil
		}
	}
	pending := pendingPrefix + core.NewID()
	globalActive.mu.Lock()
	if r := globalActive.runs.Live(s.dir, key, func(ActiveRun) bool { return true }); r != nil {
		globalActive.mu.Unlock()
		if strings.HasPrefix(r.RunID, pendingPrefix) {
			return nil, core.Error{Kind: core.Conflict, Detail: "an insights run for this period is starting — try again in a moment"}
		}
		return strptr(r.RunID), nil
	}
	globalActive.runs.Register(s.dir, ActiveRun{RunID: pending, ReportKey: key, StartedAt: chronotime.Now()})
	globalActive.mu.Unlock()
	reserved := true
	defer func() {
		if reserved {
			globalActive.mu.Lock()
			globalActive.runs.RemoveRun(s.dir, pending)
			globalActive.mu.Unlock()
		}
	}()
	before, _ := ReportStatusAt(s.dir, key, false)
	collector, e := materializeCollector(s.dir)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "prepare insights collector: " + e.Error()}
	}
	base, stem, ok := artifactStem(s.dir, key)
	if !ok {
		return nil, core.Error{Kind: core.Invalid, Detail: "invalid insights report key"}
	}
	manifest := transcript.JoinPath(base, "completion-"+stem+".json")
	mode = recoveryMode(s.dir, key, mode)
	prompt := BuildRunPrompt(kind, offset, asOf, collector, mode)
	meta := orderedjson.New()
	meta.Set("source", "insights")
	if model := strings.TrimSpace(cfg.Model); model != "" {
		meta.Set("model", model)
	}
	raw, _ := orderedjson.Marshal(meta)
	title := "Insights: " + kind.Word()
	session, e := s.o.Manager.Create(ctx, ws, user, sessionmanager.CreateRequest{Kind: "agent", Provider: &provider, Title: &title, CWD: &s.dir, Meta: raw}, nil)
	if e != nil {
		return nil, e
	}
	s.mu.Lock()
	s.owned[session.ID] = struct{}{}
	s.mu.Unlock()
	globalActive.mu.Lock()
	r := globalActive.runs.Live(s.dir, key, func(ActiveRun) bool { return true })
	if r == nil || r.RunID != pending {
		globalActive.mu.Unlock()
		_ = s.archiveSession(context.WithoutCancel(ctx), session.ID)
		return nil, core.Error{Kind: core.Conflict, Detail: "insights admission expired; retry the run"}
	}
	e = os.MkdirAll(base, 0777)
	if e == nil {
		attempt := nextAttempt(completionManifest(manifest), mode == Manual)
		v := orderedjson.New()
		v.Set("run_id", session.ID)
		v.Set("complete", false)
		v.Set("attempt", attempt)
		b, _ := orderedjson.Marshal(v)
		e = writeAtomic(manifest, b)
	}
	if e != nil {
		globalActive.mu.Unlock()
		_ = s.archiveSession(context.WithoutCancel(ctx), session.ID)
		return nil, core.Error{Kind: core.Internal, Detail: "prepare insights completion: " + e.Error()}
	}
	globalActive.runs.RemoveRun(s.dir, pending)
	watched := ActiveRun{RunID: session.ID, ReportKey: key, ReportRevision: before.HTMLRevision, StartedAt: chronotime.Now()}
	globalActive.runs.Register(s.dir, watched)
	reserved = false
	globalActive.mu.Unlock()
	completion := orderedjson.New()
	completion.Set("run_id", session.ID)
	completion.Set("complete", true)
	c, _ := orderedjson.Marshal(completion)
	final, _ := orderedjson.Marshal(manifest)
	temp, _ := orderedjson.Marshal(manifest + ".tmp")
	prompt += fmt.Sprintf("\n\nAfter ALL report HTML, summary markdown, metrics JSON, index.json and index.action_ledger updates are complete and closed, write exactly %s to %s. Your LAST action must be an atomic rename from %s to %s, replacing its pending manifest. Never write directly to the final manifest.", c, temp, temp, final)
	if !s.watch(watched, prompt) {
		_ = s.archiveSession(context.WithoutCancel(ctx), session.ID)
		return nil, core.Error{Kind: core.Conflict, Detail: "insights service is shutting down"}
	}
	return strptr(session.ID), nil
}
func (s *Service) watch(run ActiveRun, prompt string) bool {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return false
	}
	s.tasks.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.tasks.Done()
		defer func() {
			if e := s.archiveSession(context.WithoutCancel(s.ctx), run.RunID); e != nil {
				slog.Warn("insights: archive run", "error", e)
			}
		}()
		if !s.o.Manager.SubmitPrompt(s.ctx, run.RunID, prompt) {
			slog.Warn("insights: session TUI never became ready", "session", run.RunID)
		}
		for s.ctx.Err() == nil && s.runAlive(s.ctx, run) {
			if sleep(s.ctx, runPoll) {
				return
			}
		}
	}()
	return true
}
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-timer.C:
		return false
	}
}
