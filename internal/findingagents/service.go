package findingagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Action string

const (
	Fix            Action = "fix"
	Verify         Action = "verify"
	RegressionTest Action = "regression_test"
)

type SessionSpec struct{ WorkspaceID, UserID, Provider, CWD, FindingID, Action, Prompt string }

// Host is the real Git/worktree, session and linked-test boundary. Production
// binds it to the retained SessionManager and owned native runner; tests replace
// only these external effects, never durable state, roles or finding transitions.
type Host interface {
	Provision(context.Context, string, string) (string, string, error)
	Head(context.Context, string) *string
	TestFiles(context.Context, string) []string
	Create(context.Context, SessionSpec) *string
	Submit(context.Context, string, string) bool
	Verify(context.Context, string, string) (string, error)
}
type Options struct {
	Store       *state.Store
	Events      *events.Bus
	Host        Host
	Providers   *meta.Registry
	Environment []string
	IsolatedE2E bool
	Repos       RepoLookup
	Wait        func(context.Context, time.Duration) error
}
type Service struct {
	o          Options
	findings   *findingsrepo.Repository
	events     *findingsrepo.Events
	roles      *access.RoleChecker
	repos      RepoLookup
	workspaces *workspaces.Repo
	settings   *settings.SettingsRepo
	life       context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	wg         sync.WaitGroup
	done       chan struct{}
}

func New(parent context.Context, o Options) (*Service, error) {
	if parent == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Events == nil || o.Host == nil || o.Providers == nil {
		return nil, errors.New("finding agents require actual state, events, provider registry, host and lifetime")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	if o.Environment == nil {
		o.Environment = os.Environ()
	}
	o.Environment = append([]string{}, o.Environment...)
	if o.Wait == nil {
		o.Wait = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	life, cancel := context.WithCancel(parent)
	repos := o.Repos
	if repos == nil {
		repos = defaultRepoLookup(o.Store)
	}
	return &Service{o: o, findings: findingsrepo.New(o.Store), events: findingsrepo.NewEvents(o.Store), roles: access.NewRoleChecker(o.Store), repos: repos, workspaces: workspaces.New(o.Store), settings: settings.New(o.Store), life: life, cancel: cancel, done: make(chan struct{})}, nil
}
func (s *Service) Admit(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.life.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Upstream, Detail: "finding agents shutting down"}
	}
	s.wg.Add(1)
	s.mu.Unlock()
	run, cancel := context.WithCancel(ctx)
	joined := make(chan struct{})
	stop := context.AfterFunc(s.life, func() { defer close(joined); cancel() })
	var once sync.Once
	return run, func() {
		once.Do(func() {
			if !stop() {
				<-joined
			}
			cancel()
			s.wg.Done()
		})
	}, nil
}
func (s *Service) startJob(job func(context.Context)) bool {
	s.mu.Lock()
	if s.closed || s.life.Err() != nil {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() { defer s.wg.Done(); job(s.life) }()
	return true
}
func (s *Service) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.cancel()
		go func() { s.wg.Wait(); close(s.done) }()
	}
	s.mu.Unlock()
	select {
	case <-s.done:
		if closer, ok := s.o.Host.(interface{ Close(context.Context) error }); ok {
			return closer.Close(ctx)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) UsesStore(store *state.Store) bool { return s != nil && s.o.Store == store }
func actor(u identity.User) string {
	if strings.TrimSpace(u.DisplayName) != "" {
		return u.DisplayName
	}
	return u.ID
}
func (s *Service) audit(ctx context.Context, f findingmodel.Finding, kind, who string, from, to *string, detail any) {
	raw, _ := json.Marshal(detail)
	_, _ = s.events.Append(ctx, f.ID, f.WorkspaceID, kind, who, from, to, raw)
}
func (s *Service) emit(f findingmodel.Finding) {
	_, _ = s.o.Events.Publish(events.FindingUpdated{WorkspaceID: f.WorkspaceID, ReviewID: f.ReviewID, FindingID: f.ID, Status: string(f.Status)})
}
func (s *Service) started(f findingmodel.Finding, a Action, sid *string) {
	_, _ = s.o.Events.Publish(events.FindingActionStarted{WorkspaceID: f.WorkspaceID, ReviewID: f.ReviewID, FindingID: f.ID, Action: string(a), SessionID: sid})
}
func (s *Service) provider(ctx context.Context, ws string) string {
	for _, entry := range s.o.Environment {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key == "OTTO_DEFAULT_PROVIDER" && utf8.ValidString(value) && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	wsDefault := ""
	if w, e := s.workspaces.Get(ctx, ws); e == nil {
		wsDefault = meta.WorkspaceDefault(w.Settings)
	}
	raw, e := s.settings.Get(ctx, "default_provider")
	if e != nil {
		return "claude"
	}
	var value any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &value)
	}
	return s.o.Providers.ResolveDefault([]string{wsDefault, meta.GlobalDefault(value)})
}
func (s *Service) spawn(ctx context.Context, f findingmodel.Finding, user, provider, cwd string, a Action, prompt string) *string {
	if _, e := s.workspaces.Get(ctx, f.WorkspaceID); e != nil {
		return nil
	}
	sid := s.o.Host.Create(ctx, SessionSpec{WorkspaceID: f.WorkspaceID, UserID: user, Provider: provider, CWD: cwd, FindingID: f.ID, Action: string(a), Prompt: prompt})
	if sid != nil {
		id := *sid
		s.startJob(func(life context.Context) { s.o.Host.Submit(life, id, prompt) })
	}
	return sid
}
func (s *Service) Action(ctx context.Context, user identity.User, id string, a Action) (findingmodel.FindingActionResp, error) {
	ctx, release, e := s.Admit(ctx)
	if e != nil {
		return findingmodel.FindingActionResp{}, e
	}
	defer release()
	cur, e := s.findings.GetFull(ctx, id)
	if e != nil {
		return findingmodel.FindingActionResp{}, e
	}
	if e = s.roles.Check(ctx, user, cur.WorkspaceID, auth.Editor); e != nil {
		return findingmodel.FindingActionResp{}, e
	}
	if a != Fix && a != Verify && a != RegressionTest {
		return findingmodel.FindingActionResp{}, core.Error{Kind: core.Invalid, Detail: "unknown finding agent action"}
	}
	if a == Verify {
		if cur.RequiresHumanApproval && cur.ApprovedAt == nil {
			return findingmodel.FindingActionResp{}, core.Error{Kind: core.Invalid, Detail: "finding requires human approval before verification"}
		}
		if cur.Status != findingmodel.StatusAccepted && cur.Status != findingmodel.StatusFixed && cur.Status != findingmodel.StatusVerified {
			return findingmodel.FindingActionResp{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("cannot verify a finding in status '%s'", cur.Status)}
		}
	}
	repo, e := s.repos.GetRepo(ctx, cur.RepoID)
	if e != nil {
		return findingmodel.FindingActionResp{}, e
	}
	f := cur
	who := actor(user)
	if a == Fix && (cur.Status == findingmodel.StatusOpen || cur.Status == findingmodel.StatusAccepted) {
		f, e = s.findings.SetStatus(ctx, id, findingmodel.StatusAccepted, who)
		if e != nil {
			return findingmodel.FindingActionResp{}, e
		}
	}
	provider := s.provider(ctx, f.WorkspaceID)
	wt, base, provisionErr := s.o.Host.Provision(ctx, repo.Path, f.ID)
	var sid *string
	if provisionErr == nil {
		prompt := FixPrompt(f)
		if a == Verify {
			prompt = VerifyPrompt(f)
		}
		if a == RegressionTest {
			prompt = RegressionPrompt(f)
		}
		var before []string
		if a == RegressionTest {
			before = s.o.Host.TestFiles(ctx, wt)
		}
		sid = s.spawn(ctx, f, user.ID, provider, wt, a, prompt)
		if sid != nil && a == Fix {
			_, _ = s.findings.SetFields(ctx, id, findingsrepo.FindingPatch{FixSessionID: sid})
			s.startJob(func(life context.Context) { s.watchFix(life, id, wt, base) })
		}
		if sid != nil && a == RegressionTest {
			s.startJob(func(life context.Context) { s.watchRegression(life, id, wt, before) })
		}
	}
	if a == Verify {
		s.started(cur, a, sid)
		evidence, verdict := s.judge(ctx, cur, wt, provisionErr)
		if verdict == nil {
			if cur.LinkedCommit == nil {
				dir := wt
				if dir == "" {
					dir = repo.Path
				}
				if head := s.o.Host.Head(ctx, dir); head != nil {
					_, _ = s.findings.SetFields(ctx, id, findingsrepo.FindingPatch{LinkedCommit: head})
				}
			}
			f, e = s.findings.SetStatus(ctx, id, findingmodel.StatusVerified, who)
			if e != nil {
				return findingmodel.FindingActionResp{}, e
			}
			from, to := string(cur.Status), "verified"
			s.audit(ctx, f, "verified", who, &from, &to, map[string]any{"commit": f.LinkedCommit, "evidence": evidence})
			s.emit(f)
		} else {
			f, e = s.findings.GetFull(ctx, id)
			if e != nil {
				return findingmodel.FindingActionResp{}, e
			}
			evidence = verdict.Error()
			s.audit(ctx, f, "verify_failed", who, nil, nil, map[string]any{"reason": evidence})
			s.emit(f)
		}
		return findingmodel.FindingActionResp{Finding: f, SessionID: sid, Note: &evidence}, nil
	}
	if a == Fix {
		from, to := string(cur.Status), string(f.Status)
		s.audit(ctx, f, "fix_requested", who, &from, &to, map[string]any{"session_id": sid})
		s.started(f, a, sid)
		s.emit(f)
	} else {
		s.started(cur, a, sid)
		s.audit(ctx, cur, "regression_test_requested", who, nil, nil, map[string]any{"session_id": sid})
	}
	f, e = s.findings.GetFull(ctx, id)
	if e != nil {
		return findingmodel.FindingActionResp{}, e
	}
	if a == RegressionTest {
		s.emit(f)
	}
	return findingmodel.FindingActionResp{Finding: f, SessionID: sid}, nil
}
func (s *Service) judge(ctx context.Context, f findingmodel.Finding, wt string, provisionErr error) (string, error) {
	if s.o.IsolatedE2E {
		return "e2e", nil
	}
	if provisionErr != nil || wt == "" {
		return "", errors.New("fix worktree unavailable — cannot run the linked test")
	}
	if f.LinkedTest == nil || strings.TrimSpace(*f.LinkedTest) == "" {
		return "", errors.New("no linked test — nothing substantiates the fix; add a regression test first")
	}
	return s.o.Host.Verify(ctx, wt, strings.TrimSpace(*f.LinkedTest))
}
func (s *Service) watchFix(ctx context.Context, id, wt, base string) {
	for elapsed := 0; elapsed < 360; {
		if s.o.Wait(ctx, 5*time.Second) != nil {
			return
		}
		elapsed += 5
		if sha := StampFix(&base, s.o.Host.Head(ctx, wt)); sha != nil {
			if f, e := s.findings.GetFull(ctx, id); e == nil {
				if f.RequiresHumanApproval && f.ApprovedAt == nil {
					return
				}
				_, _ = s.findings.SetFields(ctx, id, findingsrepo.FindingPatch{LinkedCommit: sha})
				if f.Status == findingmodel.StatusAccepted || f.Status == findingmodel.StatusOpen {
					if f2, e := s.findings.SetStatus(ctx, id, findingmodel.StatusFixed, "fix-agent"); e == nil {
						from, to := string(f.Status), "fixed"
						s.audit(ctx, f2, "fix_applied", "fix-agent", &from, &to, map[string]any{"commit": *sha})
						s.emit(f2)
					}
				}
			}
			return
		}
	}
}
func (s *Service) watchRegression(ctx context.Context, id, wt string, before []string) {
	for elapsed := 0; elapsed < 360; {
		if s.o.Wait(ctx, 5*time.Second) != nil {
			return
		}
		elapsed += 5
		if test := NewTest(before, s.o.Host.TestFiles(ctx, wt)); test != nil {
			_, _ = s.findings.SetFields(ctx, id, findingsrepo.FindingPatch{LinkedTest: test})
			if f, e := s.findings.GetFull(ctx, id); e == nil {
				s.audit(ctx, f, "regression_test_added", "test-agent", nil, nil, map[string]any{"test": *test})
				s.emit(f)
			}
			return
		}
	}
}
