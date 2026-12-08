package runwithotto

import (
	"context"
	"errors"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/core"
	"otto/internal/findingsrepo"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"otto/internal/redact"
	"strings"
)

// Sources borrows real repositories on the Service's selected Store and the
// host's Issues transport pool. It owns no alternate cache or successful reader.
type SourcesOptions struct {
	Service *Service
	Clients *issues.ClientPool
}
type Sources struct {
	s         *Service
	clients   *issues.ClientPool
	roles     *access.RoleChecker
	users     *identity.Repo
	findings  *findingsrepo.Repository
	product   *productrepo.Repository
	scheduled *automation.ScheduledTasksRepo
	issues    *issues.Repository
}

func NewSources(o SourcesOptions) (*Sources, error) {
	if o.Service == nil || o.Clients == nil || o.Service.ctx.Err() != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "run sources require actual service and shared issue client pool"}
	}
	db := o.Service.o.Store
	return &Sources{s: o.Service, clients: o.Clients, roles: access.NewRoleChecker(db), users: identity.New(db), findings: findingsrepo.New(db), product: productrepo.New(db), scheduled: automation.NewScheduledTasksRepo(db), issues: issues.NewRepository(db)}, nil
}
func sameWorkspace(run, source, what string) error {
	if run != source {
		return core.Error{Kind: core.NotFound, Detail: what}
	}
	return nil
}
func cleanSource(value string) string {
	value = redact.RedactText(value).Value
	if len(value) <= 12000 {
		return value
	}
	return clipUTF8(value, 12000) + "\n…(truncated)"
}
func stripTags(value string) string {
	out := []rune{}
	tag := false
	for _, r := range value {
		switch r {
		case '<':
			tag = true
		case '>':
			tag = false
		default:
			if !tag {
				out = append(out, r)
			}
		}
	}
	return string(out)
}
func (s *Sources) checkRepo(ctx context.Context, workspace, creator, id string) error {
	missing := func() error { return core.Error{Kind: core.NotFound, Detail: "repo"} }
	repo, err := s.s.gitHost.GetRepo(ctx, id)
	if err != nil {
		var p core.Error
		if errors.As(err, &p) && p.Kind == core.NotFound {
			return missing()
		}
		return err
	}
	if repo.WorkspaceID == workspace {
		return nil
	}
	user, err := s.users.Get(ctx, creator)
	if err != nil {
		var p core.Error
		if errors.As(err, &p) && p.Kind == core.NotFound {
			return missing()
		}
		return err
	}
	if err = s.roles.Check(ctx, user, repo.WorkspaceID, auth.Editor); err != nil {
		var p core.Error
		if errors.As(err, &p) && (p.Kind == core.Forbidden || p.Kind == core.NotFound || p.Kind == core.Unauthorized) {
			return missing()
		}
		return err
	}
	return nil
}
func (s *Sources) ResolveRepo(ctx context.Context, workspace, creator string, explicit *string, kind SourceKind, ref string) (RepoRef, error) {
	ctx, done, err := s.s.admit(ctx)
	if err != nil {
		return RepoRef{}, err
	}
	defer done()
	repo, err := s.resolveRepo(ctx, workspace, explicit, kind, ref)
	if err != nil {
		return repo, err
	}
	if repo.WorkspaceID != workspace {
		if err = s.checkRepo(ctx, workspace, creator, repo.ID); err != nil {
			return RepoRef{}, err
		}
	}
	return repo, nil
}
func (s *Sources) resolveRepo(ctx context.Context, workspace string, explicit *string, kind SourceKind, ref string) (RepoRef, error) {
	if explicit != nil && *explicit != "" {
		return s.s.gitHost.GetRepo(ctx, *explicit)
	}
	switch kind {
	case SourceGithubPR, SourceGithubIssue:
		ownerRepo, _, ok := strings.Cut(ref, "#")
		if ok {
			repos, err := s.s.gitHost.ListRepos(ctx, workspace)
			if err != nil {
				return RepoRef{}, err
			}
			for _, repo := range repos {
				if repo.RemoteURL != nil && strings.Contains(*repo.RemoteURL, ownerRepo) {
					return repo, nil
				}
			}
		}
	case SourceFinding:
		finding, err := s.findings.GetFull(ctx, ref)
		if err == nil && finding.RepoID != "" {
			repo, err := s.s.gitHost.GetRepo(ctx, finding.RepoID)
			if err == nil {
				return repo, nil
			}
		}
	}
	repos, err := s.s.gitHost.ListRepos(ctx, workspace)
	if err != nil {
		return RepoRef{}, err
	}
	if len(repos) == 0 {
		return RepoRef{}, core.Error{Kind: core.Invalid, Detail: "no git repo registered in this workspace; register one or pass repo_id"}
	}
	return repos[0], nil
}
func (s *Sources) Resolve(ctx context.Context, run Run, repo RepoRef) (ResolvedSource, error) {
	ctx, done, err := s.s.admit(ctx)
	if err != nil {
		return ResolvedSource{}, err
	}
	defer done()
	switch run.SourceKind {
	case SourceJira:
		return s.resolveJira(ctx, run)
	case SourceConfluence:
		return s.resolveConfluence(ctx, run)
	case SourceGithubPR:
		return s.resolvePR(ctx, run, repo)
	case SourceGithubIssue:
		return s.resolveIssue(ctx, run, repo)
	case SourceChannel:
		return resolveChannel(run), nil
	case SourceProductStory:
		return s.resolveStory(ctx, run)
	case SourceFinding:
		return s.resolveFinding(ctx, run)
	case SourceTest:
		return s.resolveTest(ctx, run)
	case SourceScheduledReport:
		return s.resolveReport(ctx, run)
	}
	return ResolvedSource{}, core.Error{Kind: core.Invalid, Detail: "unsupported run source kind"}
}
