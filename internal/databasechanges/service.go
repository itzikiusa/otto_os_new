package databasechanges

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"otto/internal/state"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

func Normalize(in Input) (Input, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" || len(in.Title) > 200 || len(in.Description) > 16384 || strings.TrimSpace(in.Script) == "" || len(in.Script) > 262144 {
		return in, core.Error{Kind: core.Invalid, Detail: "provide a title (1–200 characters), script (up to 256 KiB), and description (up to 16 KiB)"}
	}
	if len(in.Targets) == 0 || len(in.Targets) > 20 {
		return in, core.Error{Kind: core.Invalid, Detail: "select between 1 and 20 database targets"}
	}
	in.Targets = append([]Target{}, in.Targets...)
	for i := range in.Targets {
		t := &in.Targets[i]
		node := strings.TrimPrefix(strings.TrimSpace(t.Node), "db:")
		bad := t.ConnectionID == "" || node == "" || len(node) > 128 || strings.ContainsAny(node, "/:")
		for _, r := range node {
			bad = bad || unicode.IsControl(r)
		}
		if bad {
			return in, core.Error{Kind: core.Invalid, Detail: "each target must identify one database, without table or schema paths"}
		}
		t.Node = "db:" + node
	}
	sort.Slice(in.Targets, func(i, j int) bool {
		a, b := in.Targets[i], in.Targets[j]
		return a.ConnectionID < b.ConnectionID || a.ConnectionID == b.ConnectionID && a.Node < b.Node
	})
	for i := 1; i < len(in.Targets); i++ {
		if in.Targets[i-1] == in.Targets[i] {
			return in, core.Error{Kind: core.Invalid, Detail: "duplicate database target"}
		}
	}
	return in, nil
}

type Options struct {
	Store         *state.Store
	Explorer      Explorer
	Authenticator Authenticator
	Lifecycle     context.Context
}
type Service struct {
	options     Options
	Repo        *Repository
	users       *identity.Repo
	connections *connectionsrepo.ConnectionsRepo
	grants      *access.GrantsRepo
	policies    *access.ResourceAccessRepo
	resources   *access.ResourceAccess
	roles       *access.RoleChecker
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	closed      bool
	wg          sync.WaitGroup
	done        chan struct{}
}

func New(o Options) (*Service, error) {
	if o.Store == nil || o.Explorer == nil || o.Authenticator == nil || o.Lifecycle == nil {
		return nil, errors.New("database changes requires actual state, explorer, authenticator and lifetime")
	}
	ctx, cancel := context.WithCancel(o.Lifecycle)
	return &Service{options: o, Repo: NewRepository(o.Store), users: identity.New(o.Store), connections: connectionsrepo.New(o.Store), grants: access.NewGrantsRepo(o.Store), policies: access.NewResourceAccessRepo(o.Store), resources: access.NewResourceAccess(o.Store), roles: access.NewRoleChecker(o.Store), ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}
func (s *Service) UsesStore(store *state.Store) bool { return s != nil && s.options.Store == store }
func (s *Service) UsesExplorer(db Explorer) bool     { return s != nil && s.options.Explorer == db }
func (s *Service) Admit(ctx context.Context) (context.Context, func(), error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "database changes service is closed"}
	}
	s.wg.Add(1)
	s.mu.Unlock()
	run, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	var once sync.Once
	return run, func() { once.Do(func() { stop(); cancel(); s.wg.Done() }) }, nil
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
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) Recover(ctx context.Context) (int64, error) { return s.Repo.RecoverInterrupted(ctx) }
func (s *Service) Authorize(ctx context.Context, user identity.User, targets []Target, op string) error {
	u, e := s.users.Get(ctx, user.ID)
	if e != nil {
		return e
	}
	if u.Disabled {
		return core.Error{Kind: core.Forbidden, Detail: "account disabled"}
	}
	if e = s.grants.CheckGlobal(ctx, u, access.Database, access.View, "Database page access required"); e != nil {
		return e
	}
	for _, t := range targets {
		c, e := s.connections.Get(ctx, t.ConnectionID)
		if e != nil {
			return e
		}
		if c.Kind != connectionsrepo.Mysql && c.Kind != connectionsrepo.Postgres {
			return core.Error{Kind: core.Invalid, Detail: "reviewed changes support MySQL and PostgreSQL connections"}
		}
		p, e := s.policies.GetPolicy(ctx, access.Connection, c.ID)
		if e != nil {
			return e
		}
		minRole := auth.Viewer
		if p.Mode == access.Legacy {
			cap := access.View
			switch op {
			case "change_submit":
				cap = access.Edit
				minRole = auth.Editor
			case "change_approve", "change_execute":
				cap = access.Admin
				minRole = auth.Admin
			}
			if e = s.grants.CheckGlobal(ctx, u, access.Database, cap, "legacy connection requires the corresponding Database capability"); e != nil {
				return e
			}
		}
		if c.WorkspaceID != nil {
			role, e := s.roles.RoleOf(ctx, u, *c.WorkspaceID)
			if e != nil {
				return e
			}
			if role == nil || access.CapabilityForRole(*role) < access.CapabilityForRole(minRole) {
				return core.Error{Kind: core.NotFound, Detail: "database change target"}
			}
		}
		if p.Mode == access.Enforced {
			child := strings.TrimPrefix(t.Node, "db:")
			ref := access.ResourceRef{Kind: access.Connection, ID: c.ID, Child: &child}
			d, e := s.resources.Evaluate(ctx, u, ref, "discover")
			if e != nil {
				return e
			}
			if !d.Allowed {
				return core.Error{Kind: core.NotFound, Detail: "database change target"}
			}
			if e = s.resources.Check(ctx, u, ref, op); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *Service) Visible(ctx context.Context, user identity.User, c Change) bool {
	for _, t := range c.Targets {
		allowed := false
		for _, op := range []string{"change_submit", "change_approve", "change_execute"} {
			if s.Authorize(ctx, user, []Target{t}, op) == nil {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return len(c.Targets) > 0
}
func (s *Service) LoadVisible(ctx context.Context, a auth.Context, id string) (Change, error) {
	if e := TokenGate(a); e != nil {
		return Change{}, e
	}
	c, e := s.Repo.Get(ctx, id)
	if e != nil {
		return c, e
	}
	if !s.Visible(ctx, a.EffectiveUser, c) {
		return Change{}, core.Error{Kind: core.NotFound, Detail: "database change"}
	}
	return c, nil
}
func (s *Service) Snapshots(ctx context.Context, c Change, executor identity.User) ([]Snapshot, error) {
	if e := s.Authorize(ctx, executor, c.Targets, "change_execute"); e != nil {
		return nil, e
	}
	out := []Snapshot{}
	for _, t := range c.Targets {
		conn, e := s.connections.Get(ctx, t.ConnectionID)
		if e != nil {
			return nil, e
		}
		if conn.ReadOnly {
			return nil, core.Error{Kind: core.Forbidden, Detail: "a read-only connection cannot execute a reviewed change"}
		}
		node := t.Node
		if e = s.options.Explorer.PreflightApprovedChange(ctx, conn.ID, executor.ID, &node, c.Script); e != nil {
			return nil, e
		}
		policy, e := s.policies.GetPolicy(ctx, access.Connection, conn.ID)
		if e != nil {
			return nil, e
		}
		fingerprint, e := s.options.Explorer.ChangeTargetFingerprint(ctx, conn.ID, executor.ID, &node)
		if e != nil {
			return nil, e
		}
		out = append(out, Snapshot{Target: t, Environment: conn.Environment.String(), PolicyRevision: policy.Revision, ConnectionFingerprint: fingerprint})
	}
	return out, nil
}
func (s *Service) FreshApproval(ctx context.Context, c Change) ([]Snapshot, error) {
	u, e := s.users.Get(ctx, c.AuthorID)
	if e != nil {
		return nil, e
	}
	if e = s.Authorize(ctx, u, c.Targets, "change_submit"); e != nil {
		return nil, e
	}
	if c.ExecutorID == nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "validate and select an executor first"}
	}
	u, e = s.users.Get(ctx, *c.ExecutorID)
	if e != nil {
		return nil, e
	}
	snap, e := s.Snapshots(ctx, c, u)
	if e != nil {
		return nil, e
	}
	hash, e := ArtifactHash(c, u.ID, snap)
	if e != nil {
		return nil, e
	}
	if hash != c.ContentHash {
		return nil, core.Error{Kind: core.Conflict, Detail: "approval is stale: revise and validate the change against current permissions and credentials"}
	}
	return snap, nil
}
func (s *Service) List(ctx context.Context, a auth.Context, before, connection *string) ([]Change, error) {
	if e := TokenGate(a); e != nil {
		return nil, e
	}
	list, e := s.Repo.List(ctx, before)
	if e != nil {
		return nil, e
	}
	out := []Change{}
	for _, c := range list {
		matches := connection == nil
		for _, t := range c.Targets {
			matches = matches || connection != nil && t.ConnectionID == *connection
		}
		if matches && s.Visible(ctx, a.EffectiveUser, c) {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *Service) Detail(ctx context.Context, a auth.Context, id string) (Detail, error) {
	c, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Detail{}, e
	}
	attempts, e := s.Repo.Attempts(ctx, id)
	if e != nil {
		return Detail{}, e
	}
	history, e := s.Repo.History(ctx, id)
	if e != nil {
		return Detail{}, e
	}
	out := []Event{}
	for _, event := range history {
		var value map[string]json.RawMessage
		// Source Value::get on a non-object yields no targets.
		if strings.HasPrefix(strings.TrimSpace(string(event.Data)), "{") {
			if e = json.Unmarshal(event.Data, &value); e != nil {
				return Detail{}, core.Error{Kind: core.Internal, Detail: "invalid revision history"}
			}
		}
		if raw, ok := value["targets"]; ok {
			var old []Target
			_, shapeErr := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &storedTargetSchema}})
			if shapeErr != nil || json.Unmarshal(raw, &old) != nil {
				return Detail{}, core.Error{Kind: core.Internal, Detail: "invalid revision history"}
			}
			historical := c
			historical.Targets = old
			if !s.Visible(ctx, a.EffectiveUser, historical) {
				continue
			}
		}
		out = append(out, event)
	}
	return Detail{Change: c, Attempts: attempts, History: out}, nil
}
func (s *Service) Create(ctx context.Context, a auth.Context, in Input) (Change, error) {
	if e := TokenGate(a); e != nil {
		return Change{}, e
	}
	in, e := Normalize(in)
	if e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, in.Targets, "change_submit"); e != nil {
		return Change{}, e
	}
	return s.Repo.Create(ctx, in, a.EffectiveUser.ID, a.RealUser.ID)
}
func (s *Service) Revise(ctx context.Context, a auth.Context, id string, revision int64, in Input) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	if e = Author(old, a); e != nil {
		return Change{}, e
	}
	in, e = Normalize(in)
	if e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, "change_submit"); e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, in.Targets, "change_submit"); e != nil {
		return Change{}, e
	}
	return s.Repo.Revise(ctx, old, in, a.EffectiveUser.ID, a.RealUser.ID)
}
func (s *Service) Validate(ctx context.Context, a auth.Context, id string, revision int64, executor string) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	if e = Author(old, a); e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, "change_submit"); e != nil {
		return Change{}, e
	}
	u, e := s.users.Get(ctx, executor)
	if e != nil {
		return Change{}, e
	}
	snap, e := s.Snapshots(ctx, old, u)
	if e != nil {
		return Change{}, e
	}
	return s.Repo.Validate(ctx, old, u.ID, snap, a.EffectiveUser.ID, a.RealUser.ID)
}
func (s *Service) Submit(ctx context.Context, a auth.Context, id string, revision int64, note string) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	if e = Author(old, a); e != nil {
		return Change{}, e
	}
	if _, e = s.FreshApproval(ctx, old); e != nil {
		return Change{}, e
	}
	return s.Repo.Transition(ctx, old, "awaiting_review", a.EffectiveUser.ID, a.RealUser.ID, note)
}
func (s *Service) Review(ctx context.Context, a auth.Context, id string, revision int64, note string, approve bool) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, "change_approve"); e != nil {
		return Change{}, e
	}
	to := "rejected"
	if approve {
		if _, e = s.FreshApproval(ctx, old); e != nil {
			return Change{}, e
		}
		to = "approved"
	} else if strings.TrimSpace(note) == "" {
		return Change{}, core.Error{Kind: core.Invalid, Detail: "explain why revision is needed"}
	}
	return s.Repo.Transition(ctx, old, to, a.EffectiveUser.ID, a.RealUser.ID, note)
}
func (s *Service) Cancel(ctx context.Context, a auth.Context, id string, revision int64) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	op := "change_execute"
	if old.Status != "running" {
		if e = Author(old, a); e != nil {
			return Change{}, e
		}
		op = "change_submit"
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, op); e != nil {
		return Change{}, e
	}
	return s.Repo.RequestCancel(ctx, old, a.EffectiveUser.ID, a.RealUser.ID)
}
func (s *Service) Reconcile(ctx context.Context, a auth.Context, id string, revision int64, attempt, outcome, note string) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, "change_execute"); e != nil {
		return Change{}, e
	}
	return s.Repo.Reconcile(ctx, old, attempt, outcome, note, a.EffectiveUser.ID, a.RealUser.ID)
}
func (s *Service) Executors(ctx context.Context, a auth.Context, id string) ([]Executor, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return nil, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, "change_submit"); e != nil {
		return nil, e
	}
	users, e := s.users.List(ctx)
	if e != nil {
		return nil, e
	}
	out := []Executor{}
	for _, u := range users {
		if s.Authorize(ctx, u, old.Targets, "change_execute") == nil {
			out = append(out, Executor{ID: u.ID, DisplayName: u.DisplayName, Username: u.Username})
		}
	}
	return out, nil
}
func ResultProgress(result model.QueryResult) (bool, int) {
	ok := !result.Errored
	n := 0
	if ok {
		n = 1
	}
	for _, next := range result.MoreResults {
		success, count := ResultProgress(next)
		ok = ok && success
		n += count
	}
	return ok, n
}
func (s *Service) Execute(ctx context.Context, a auth.Context, token, id string, revision int64) (Change, error) {
	old, e := s.LoadVisible(ctx, a, id)
	if e != nil {
		return Change{}, e
	}
	if e = Expected(old, revision); e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, a.EffectiveUser, old.Targets, "change_execute"); e != nil {
		return Change{}, e
	}
	snap, e := s.FreshApproval(ctx, old)
	if e != nil {
		return Change{}, e
	}
	if old.ApprovedBy == nil {
		return Change{}, core.Error{Kind: core.Conflict, Detail: "independent approval required"}
	}
	approver, e := s.users.Get(ctx, *old.ApprovedBy)
	if e != nil {
		return Change{}, e
	}
	if e = s.Authorize(ctx, approver, old.Targets, "change_approve"); e != nil {
		return Change{}, e
	}
	run, release, e := s.Admit(s.ctx)
	if e != nil {
		return Change{}, e
	}
	if _, e = s.Repo.Claim(ctx, old, snap, a.EffectiveUser.ID, a.RealUser.ID); e != nil {
		release()
		return Change{}, e
	}
	current, e := s.Repo.Get(run, id)
	if e != nil {
		release()
		return Change{}, e
	}
	go func() { defer release(); s.runClaimed(run, old, a, token) }()
	return current, nil
}
func (s *Service) eligibility(ctx context.Context, a auth.Context, token string, current Change, approver identity.User) error {
	live, e := s.options.Authenticator.Authenticate(ctx, token)
	if e != nil {
		return e
	}
	if e = TokenGate(live); e != nil {
		return e
	}
	if live.EffectiveUser.ID != a.EffectiveUser.ID || live.RealUser.ID != a.RealUser.ID {
		return core.Error{Kind: core.Forbidden, Detail: "executor identity changed"}
	}
	author, e := s.users.Get(ctx, current.AuthorID)
	if e != nil {
		return e
	}
	if e = s.Authorize(ctx, author, current.Targets, "change_submit"); e != nil {
		return e
	}
	return s.Authorize(ctx, approver, current.Targets, "change_approve")
}
func (s *Service) runAttempt(ctx context.Context, a auth.Context, token string, current Change, attempt Attempt, approver identity.User) (bool, *int) {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	type outcome struct {
		value model.QueryResult
		err   error
	}
	done := make(chan outcome, 1)
	s.wg.Add(1) // The admitted rollout keeps the counter nonzero through this child admission.
	go func() {
		defer s.wg.Done()
		v, e := s.options.Explorer.ExecuteApprovedChange(run, current.ID, attempt.ID, a.EffectiveUser.ID)
		done <- outcome{v, e}
	}()
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case r := <-done:
			if r.err != nil {
				return false, nil
			}
			ok, n := ResultProgress(r.value)
			return ok, &n
		case <-tick.C:
			if s.eligibility(ctx, a, token, current, approver) != nil {
				_, _ = s.Repo.RequestCancel(ctx, current, a.EffectiveUser.ID, a.RealUser.ID)
				select {
				case <-done:
				case <-time.After(5 * time.Second):
				}
				return false, nil
			}
			tick.Reset(500 * time.Millisecond)
		case <-ctx.Done():
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
			return false, nil
		}
	}
}
func (s *Service) runClaimed(ctx context.Context, change Change, a auth.Context, token string) {
	func() {
		attempts, e := s.Repo.Attempts(ctx, change.ID)
		if e != nil {
			return
		}
		for _, attempt := range attempts {
			if attempt.State != "queued" {
				continue
			}
			live, e := s.options.Authenticator.Authenticate(ctx, token)
			if e != nil || TokenGate(live) != nil || live.EffectiveUser.ID != a.EffectiveUser.ID || live.RealUser.ID != a.RealUser.ID {
				return
			}
			current, e := s.Repo.Get(ctx, change.ID)
			if e != nil {
				return
			}
			if current.Status != "running" {
				break
			}
			if _, e = s.FreshApproval(ctx, current); e != nil {
				return
			}
			if current.ApprovedBy == nil {
				return
			}
			approver, e := s.users.Get(ctx, *current.ApprovedBy)
			if e != nil || s.Authorize(ctx, approver, current.Targets, "change_approve") != nil {
				return
			}
			if e = s.Repo.StartAttempt(ctx, attempt.ID); e != nil {
				return
			}
			success, completed := s.runAttempt(ctx, a, token, current, attempt, approver)
			recorded := false
			for _, delay := range []time.Duration{0, 250 * time.Millisecond, time.Second} {
				if delay > 0 {
					timer := time.NewTimer(delay)
					select {
					case <-timer.C:
					case <-ctx.Done():
						timer.Stop()
						return
					}
				}
				e = s.Repo.FinishAttempt(ctx, attempt.ID, success, completed)
				if e == nil {
					recorded = true
					break
				}
				var ce core.Error
				if errors.As(e, &ce) && ce.Kind == core.Conflict {
					break
				}
			}
			if !success || !recorded {
				break
			}
		}
	}()
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = s.Repo.Finish(finish, change.ID, a.EffectiveUser.ID, a.RealUser.ID)
}
