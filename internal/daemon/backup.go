package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync"

	"otto/internal/auth"
	"otto/internal/backup"
	"otto/internal/backup/archive"
	backupgit "otto/internal/backup/git"
	"otto/internal/backuphttp"
	"otto/internal/connectionshttp"
	"otto/internal/k8s"
	"otto/internal/meta"
	"otto/internal/state"
	"otto/internal/vault"
)

// These are captured OS facts, not authentication/service replacements. Nil
// Environment and empty GitBinary retain source production behavior; private
// fixtures supply HOME/PATH and an explicit nonexistent binary, never discovery.
type backupHostOptions struct {
	Home, Version    string
	Environment      []string
	GitBinary        string
	NeutralGit       bool
	GitSync          backuphttp.GitSyncService
	InvalidateGrants func()
}

// The registry is the same concrete owner already borrowed by session startup.
// Settings import must update live state instead of merely persisting SQL.
type backupLiveEffects struct{ providers *meta.Registry }

func (e backupLiveEffects) ReloadProviders(raw json.RawMessage)      { e.providers.Reload(raw) }
func (e backupLiveEffects) SetDisabledProviders(names []string)      { e.providers.SetDisabled(names) }
func (e backupLiveEffects) SetExtraKubeconfigPlugins(names []string) { k8s.SetExtraPlugins(names) }
func (e backupLiveEffects) SetSkipPermissions(skip bool, raw json.RawMessage) {
	var overrides any
	if len(raw) != 0 {
		overrides = raw
	}
	e.providers.SetSkipPermissions(skip, overrides)
}

// HTTP owns request admission/cancellation/body callbacks. Git and archive own
// accepted mutations. All must join before the borrowed Vault/Store are closed.
type backupRuntime struct {
	service  *backup.Service
	archive  *archive.Engine
	git      *backupgit.Transport
	handler  *backuphttp.Handler
	profiles connectionshttp.ProfileExporter
	vault    *vault.Engine
	cancel   context.CancelFunc
	once     sync.Once
	closeErr error
}

func backupNilProfile(p connectionshttp.ProfileExporter) bool {
	if p == nil {
		return true
	}
	v := reflect.ValueOf(p)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Interface, reflect.Chan, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func composeBackup(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, providers *meta.Registry, vaultEngine *vault.Engine, profiles connectionshttp.ProfileExporter, options backupHostOptions) (owned *backupRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || policy.store != store || policy.grants == nil || providers == nil || vaultEngine == nil || backupNilProfile(profiles) || options.Home == "" || options.Version == "" || options.InvalidateGrants == nil {
		return nil, errors.New("backup composition requires actual lifetime/state/auth/policy/provider registry/Vault/original connection handler, captured HOME/version and grants invalidation")
	}
	if err = parent.Err(); err != nil {
		return nil, context.Cause(parent)
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	env := options.Environment
	if env == nil {
		env = awsSourceEnvironment(options.Home)
	} else {
		env = append([]string{}, env...)
	}
	ctx, cancel := context.WithCancel(parent)
	r := &backupRuntime{profiles: profiles, vault: vaultEngine, cancel: cancel}
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	r.service, err = backup.New(backup.Options{Store: store, DataDir: dir, Version: options.Version, Effects: backupLiveEffects{providers}})
	if err != nil {
		return nil, err
	}
	r.archive, err = archive.New(archive.Options{Lifecycle: ctx, Store: store, DataDir: dir, Version: options.Version, Vault: vaultEngine})
	if err != nil {
		return nil, err
	}
	gitSync := options.GitSync
	if gitSync == nil && options.NeutralGit {
		gitSync = backuphttp.NewNeutralGitSyncService(r.archive)
	}
	if gitSync == nil {
		r.git, gitSync, err = newDaemonBackupGitSync(ctx, r.archive, env, options.GitBinary)
		if err != nil {
			return nil, err
		}
	}
	r.handler, err = backuphttp.New(backuphttp.Options{Lifecycle: ctx, Store: store, Service: r.service, Archive: r.archive, Git: r.git, GitSync: gitSync, Profiles: profiles, Resolve: awsFullAuthContext(tokens), Policy: backuphttp.NewPolicy(store), InvalidateGrants: options.InvalidateGrants})
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (r *backupRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.handler.ServeHTTP(w, request)
}
func (r *backupRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		if r.handler != nil {
			r.handler.Close()
		}
		if r.git != nil {
			r.closeErr = r.git.Close()
		}
		if r.archive != nil {
			r.archive.Close()
		}
		if r.cancel != nil {
			r.cancel()
		}
	})
	return r.closeErr
}
func dispatchBackup(next http.Handler, runtime *backupRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if backuphttp.HandlesHTTP(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
