package repodirectory

import (
	"context"
	"errors"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
)

// SessionReader is implemented by the actual SessionManager; its Get delegates
// to sessionsrepo.Get. The resolver borrows it and never starts a session.
type SessionReader interface {
	Get(context.Context, string) (sessionmodel.Session, error)
}
type Options struct {
	Store     *state.Store
	Sessions  SessionReader
	Source    RepoSource
	LookupEnv LookupEnv
}
type Resolver struct {
	store      *state.Store
	sessions   SessionReader
	source     RepoSource
	roles      *access.RoleChecker
	workspaces *workspaces.Repo
	grants     *access.GrantsRepo
	options    Options
}

func New(o Options) (*Resolver, error) {
	if o.Store == nil || o.Sessions == nil {
		return nil, errors.New("repository directory requires actual store and session reader")
	}
	if o.LookupEnv == nil {
		o.LookupEnv = os.LookupEnv
	}
	if o.Source == nil {
		o.Source = NewNeutralRepoSource()
	}
	return &Resolver{o.Store, o.Sessions, o.Source, access.NewRoleChecker(o.Store), workspaces.New(o.Store), access.NewGrantsRepo(o.Store), o}, nil
}
func (r *Resolver) Visible(ctx context.Context, user identity.User, pin *string) ([]Entry, error) {
	cap, e := r.grants.CapabilityOf(ctx, user, access.Git)
	if e != nil {
		return nil, e
	}
	if cap < access.View {
		return nil, core.Error{Kind: core.Forbidden, Detail: "requires git:view"}
	}
	all, e := r.source.ListAllRepos(ctx)
	if e != nil {
		return nil, e
	}
	names := map[string]string{}
	seen := map[string]bool{}
	for _, repo := range all {
		ws := repo.WorkspaceID
		if pin != nil && *pin != ws || seen[ws] {
			continue
		}
		seen[ws] = true
		if e = r.roles.Check(ctx, user, ws, auth.Viewer); e != nil {
			continue
		}
		name := ws
		if workspace, e := r.workspaces.Get(ctx, ws); e == nil {
			name = workspace.Name
		}
		names[ws] = name
	}
	out := []Entry{}
	for _, repo := range all {
		if name, visible := names[repo.WorkspaceID]; visible {
			out = append(out, Entry{Repo: repo, WorkspaceName: name})
		}
	}
	return out, nil
}

type CallerSession struct {
	CWD         string
	WorkspaceID string
}

func (r *Resolver) caller(ctx context.Context, a auth.Context) *CallerSession {
	sid := a.ManagedSessionID
	if sid == nil {
		sid = a.MCPSessionID
	}
	if sid == nil {
		return nil
	}
	session, e := r.sessions.Get(ctx, *sid)
	if e != nil {
		return nil
	}
	return &CallerSession{session.CWD, session.WorkspaceID}
}
func (r *Resolver) Resolve(ctx context.Context, a auth.Context, reference, workspaceFilter *string) (Resolved, error) {
	session := r.caller(ctx, a)
	return r.ResolveIn(ctx, a, session, reference, workspaceFilter)
}
func nonempty(p *string) *string {
	if p == nil || *p == "" {
		return nil
	}
	return p
}
func (r *Resolver) ResolveIn(ctx context.Context, a auth.Context, session *CallerSession, reference, workspaceFilter *string) (Resolved, error) {
	var pin *string
	if a.MCPScope != nil {
		pin = nonempty(a.MCPScope.WorkspaceID)
	}
	filter := nonempty(workspaceFilter)
	if pin != nil && filter != nil && *pin != *filter {
		return Resolved{}, core.Error{Kind: core.Forbidden, Detail: "this token is scoped to workspace '" + *pin + "'"}
	}
	entries, e := r.Visible(ctx, a.EffectiveUser, pin)
	if e != nil {
		return Resolved{}, e
	}
	if filter != nil {
		kept := []Entry{}
		for _, entry := range entries {
			if entry.Repo.WorkspaceID == *filter {
				kept = append(kept, entry)
			}
		}
		entries = kept
	}
	prefer := filter
	if prefer == nil && session != nil {
		prefer = &session.WorkspaceID
	}
	var ref *string
	if reference != nil {
		v := strings.TrimSpace(*reference)
		if v != "" {
			ref = &v
		}
	}
	if ref != nil {
		hit, e := found(Match(entries, *ref, prefer, r.options.LookupEnv), *ref)
		if e != nil {
			return Resolved{}, e
		}
		if hit != nil {
			return *hit, nil
		}
		if path, valid := NormalizePath(*ref, r.options.LookupEnv); valid && isPathRef(*ref) {
			match := r.checkoutRemote(ctx, entries, path, prefer)
			hit, e := found(match, *ref)
			if e != nil {
				return Resolved{}, e
			}
			if hit != nil {
				return *hit, nil
			}
		}
		return Resolved{}, NotFoundError("no git repository matches '"+*ref+"'", *ref, entries)
	}
	if session != nil {
		hit, e := found(settle(pathMatches(entries, session.CWD, r.options.LookupEnv), BySessionCWD, prefer), session.CWD)
		if e != nil {
			return Resolved{}, e
		}
		if hit == nil {
			hit, e = found(r.checkoutRemote(ctx, entries, session.CWD, prefer), session.CWD)
			if e != nil {
				return Resolved{}, e
			}
		}
		if hit != nil {
			hit.MatchedBy = BySessionCWD
			return *hit, nil
		}
		return Resolved{}, NotFoundError("no repo_id given and this session's working directory ("+session.CWD+") is not inside a registered repo whose remote Otto knows", session.CWD, entries)
	}
	return Resolved{}, NotFoundError("repo_id is required (no calling session to infer it from)", "", entries)
}
func found(m MatchResult, label string) (*Resolved, error) {
	if m.Entry != nil {
		return &Resolved{Entry: cloneEntry(*m.Entry), MatchedBy: m.MatchedBy}, nil
	}
	if len(m.Ambiguous) > 0 {
		return nil, AmbiguousError(label, m.Ambiguous)
	}
	return nil, nil
}

// The only filesystem existence check is this fallback for an unregistered
// checkout. Direct registered-path matches remain lexical even if gone on disk.
// Actual Git operations are local read-only commands; no remote is contacted.
func (r *Resolver) checkoutRemote(ctx context.Context, entries []Entry, path string, prefer *string) MatchResult {
	if !filepath.IsAbs(path) {
		return MatchResult{}
	}
	if _, e := os.Stat(path); e != nil {
		return MatchResult{}
	}
	top, e := r.source.CheckoutToplevel(ctx, path)
	if e != nil {
		return MatchResult{}
	}
	direct := settle(pathMatches(entries, top, r.options.LookupEnv), ByPath, prefer)
	if direct.Entry != nil {
		return direct
	}
	remote, e := r.source.CheckoutOriginURL(ctx, top)
	if e != nil {
		return MatchResult{}
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return MatchResult{}
	}
	return settle(remoteMatches(entries, remote), ByRemote, prefer)
}
