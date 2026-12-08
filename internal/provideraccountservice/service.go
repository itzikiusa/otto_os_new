// Package provideraccountservice composes the source subscription-profile HTTP
// operations with actual owner metadata, workspace roles and the session manager.
// Native provider credentials remain in the isolated provider-owned home.
package provideraccountservice

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/access"
	"otto/internal/accountsrepo"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/provideraccounts"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type Options struct {
	Store         *state.Store
	Manager       *sessionmanager.Manager
	DataDir, Home string
	Inherited     provideraccounts.EnvironmentLookup
}
type Service struct {
	repo       *accountsrepo.ProviderAccountsRepo
	roles      *access.RoleChecker
	workspaces *workspaces.Repo
	manager    *sessionmanager.Manager
	runtime    *provideraccounts.Runtime
	root       string
}

func New(o Options) (*Service, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Manager == nil || !filepath.IsAbs(o.DataDir) || !filepath.IsAbs(o.Home) {
		return nil, errors.New("provider accounts require actual state, manager and absolute owned data/HOME")
	}
	repo := accountsrepo.New(o.Store)
	s := &Service{repo: repo, roles: access.NewRoleChecker(o.Store), workspaces: workspaces.New(o.Store), manager: o.Manager, root: filepath.Join(o.DataDir, "provider-accounts")}
	s.runtime = provideraccounts.New(provideraccounts.Options{DataDir: o.DataDir, Accounts: repo, Program: o.Manager.ProviderProgram, Inherited: o.Inherited, Run: func(ctx context.Context, spec provideraccounts.CommandSpec) (provideraccounts.ProcessOutput, error) {
		return run(ctx, spec, o.Home)
	}})
	return s, nil
}
func (s *Service) List(ctx context.Context, a auth.Context) ([]accountsrepo.ProviderAccount, error) {
	return s.repo.List(ctx, a.EffectiveUser.ID)
}
func (s *Service) Create(ctx context.Context, a auth.Context, request accountsrepo.CreateProviderAccount) (accountsrepo.ProviderAccount, error) {
	if a.RealUser.ID != a.EffectiveUser.ID {
		return accountsrepo.ProviderAccount{}, core.Error{Kind: core.Forbidden, Detail: "cannot create subscription profiles while impersonating"}
	}
	account, err := s.repo.Create(ctx, a.EffectiveUser.ID, request.Provider, request.Label)
	if err != nil {
		return account, err
	}
	home, err := provideraccounts.AccountHome(s.root, account.ID)
	if err == nil {
		err = provideraccounts.PrepareHome(home)
	}
	// Source inserts metadata first. A home error does not silently erase the row.
	return account, err
}
func (s *Service) Status(ctx context.Context, a auth.Context, id string) (provideraccounts.StatusResult, error) {
	return s.runtime.Status(ctx, a.EffectiveUser.ID, id)
}
func (s *Service) Login(ctx context.Context, a auth.Context, id string, request accountsrepo.LoginProviderAccount) (sessionmodel.Session, error) {
	var zero sessionmodel.Session
	if a.RealUser.ID != a.EffectiveUser.ID {
		return zero, core.Error{Kind: core.Forbidden, Detail: "cannot sign into a subscription while impersonating"}
	}
	account, err := s.repo.Get(ctx, a.EffectiveUser.ID, id)
	if err != nil {
		return zero, err
	}
	if err = s.roles.Check(ctx, a.EffectiveUser, request.WorkspaceID, auth.Editor); err != nil {
		return zero, err
	}
	workspace, err := s.workspaces.Get(ctx, request.WorkspaceID)
	if err != nil {
		return zero, err
	}
	args, err := provideraccounts.LoginArgs(account.Provider)
	if err != nil {
		return zero, err
	}
	spec, err := s.runtime.AccountSpec(account, args)
	if err != nil {
		return zero, err
	}
	env := make([][2]string, 0, len(spec.Env))
	for _, entry := range spec.Env {
		env = append(env, [2]string{entry.Key, entry.Value})
	}
	shell, title := "shell", "Sign in: "+account.Provider+" · "+account.Label
	meta, _ := json.Marshal(map[string]string{"source": "provider-login", "login_account_id": id})
	s.runtime.InvalidateStatus(a.EffectiveUser.ID, id)
	return s.manager.Create(ctx, workspace, a.EffectiveUser.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &shell, Title: &title, CWD: spec.Cwd, Meta: meta}, &pty.CommandSpec{Program: spec.Program, Args: spec.Args, CWD: spec.Cwd, Env: env})
}
func (s *Service) Close(ctx context.Context) error { return s.runtime.Close(ctx) }

// Source Command::output uses inherited environment, ordered spec overrides and
// kill_on_drop. The actual CommandContext owns/reaps its direct child on cancel;
// WaitDelay also joins output copying when a descendant retains a descriptor.
// Never return or log provider stdout/stderr (they can contain account details).
func run(ctx context.Context, spec provideraccounts.CommandSpec, home string) (provideraccounts.ProcessOutput, error) {
	command := exec.CommandContext(ctx, spec.Program, spec.Args...)
	if spec.Cwd != nil {
		command.Dir = *spec.Cwd
	}
	command.Env = append([]string{}, os.Environ()...)
	set := func(key, value string) {
		prefix := key + "="
		next := command.Env[:0]
		for _, entry := range command.Env {
			if !strings.HasPrefix(entry, prefix) {
				next = append(next, entry)
			}
		}
		command.Env = append(next, prefix+value)
	}
	set("HOME", home)
	for _, entry := range spec.Env {
		set(entry.Key, entry.Value)
	}
	command.WaitDelay = time.Second
	output, err := command.Output()
	if ctx.Err() != nil {
		return provideraccounts.ProcessOutput{}, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return provideraccounts.ProcessOutput{Success: false, Stdout: output}, nil
	}
	return provideraccounts.ProcessOutput{Success: err == nil, Stdout: output}, err
}
