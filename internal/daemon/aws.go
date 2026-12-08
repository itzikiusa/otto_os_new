package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/aws/install"
	"otto/internal/awsconsole"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/spa"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// awsRuntime owns the service's managed downloads/cleanup and the installer.
// Application shutdown must close this runtime before its manager/store/bus.
type awsRuntime struct {
	handler   awsConsoleHandler
	service   *aws.Service
	installer *install.Installer
	closeOnce sync.Once
}

type awsConsoleHandler interface {
	Handles(*http.Request) bool
	http.Handler
}

type awsConsoleOptions struct {
	admission        awsconsole.Options
	runtime          *awsRuntime
	events           *events.Bus
	home             string
	environment      []string
	ec2ListProjector aws.EC2ListProjector
}

func (r *awsRuntime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		if r.service != nil {
			r.service.Close()
		}
		if r.installer != nil {
			_ = r.installer.Close()
		}
	})
}

// Keep the normal daemon environment, including configured AWS profile paths
// and executable search order. The injected HOME also reaches actual children.
// Environment contents never enter API responses or logs.
func awsSourceEnvironment(home string) []string {
	env := append([]string{}, os.Environ()...)
	if home == "" {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, "HOME=") {
			out = append(out, entry)
		}
	}
	return append(out, "HOME="+home)
}
func awsFullAuthContext(tokens *auth.Repo) func(*http.Request) (auth.Context, error) {
	return func(r *http.Request) (auth.Context, error) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		// Preserve managed/MCP/share/effective-user context. The real AWS handler
		// applies its source restrictions and stamps request credential authority.
		return tokens.Authenticate(r.Context(), header[7:])
	}
}
func awsManagerConnectionSpawn(store *state.Store, manager *sessionmanager.Manager) aws.CommandSpawner {
	repo := workspaces.New(store)
	return func(ctx context.Context, workspaceID, userID, provider string, spec pty.CommandSpec, title string, meta json.RawMessage) (sessionmodel.Session, error) {
		workspace, err := repo.Get(ctx, workspaceID)
		if err != nil {
			return sessionmodel.Session{}, err
		}
		return manager.Create(ctx, workspace, userID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Title: &title, Meta: meta}, &spec)
	}
}
func composeAWS(ctx context.Context, store *state.Store, tokens *auth.Repo, bus *events.Bus, policy authRoutePolicy, manager *sessionmanager.Manager, options BootOptions, packages *spa.FirstPartyPluginUI) (runtime *awsRuntime, err error) {
	if store == nil || tokens == nil || bus == nil || manager == nil {
		return nil, fmt.Errorf("AWS composition requires actual store, authentication, events and session manager")
	}
	dir, err := ownedStateDirectory(ctx, store)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	if options.Home != nil {
		if selected, ok := options.Home(); ok {
			home = selected
		}
	}
	env := awsSourceEnvironment(home)
	paths := install.Paths{DataDir: dir, Home: home, Env: env}
	runtime = &awsRuntime{}
	defer func() {
		if err != nil {
			runtime.Close()
		}
	}()
	disabled := builtinAWSConsoleEditionDisabled || options.DisableBuiltinAWSConsole
	if !disabled {
		runtime.installer, err = install.NewInstaller(install.InstallerOptions{Paths: paths, Events: bus, Context: ctx})
		if err != nil {
			return runtime, err
		}
	}
	runtime.service, err = aws.NewService(aws.Options{
		Lifecycle: ctx, Store: store, Secrets: options.Secrets, Events: bus, DataDir: dir, Home: home,
		Binary: func() (string, error) {
			if path := install.Locate(paths); path != nil {
				return *path, nil
			}
			return "", core.Error{Kind: core.Invalid, Detail: aws.NotInstalledMessage}
		},
		Runner: aws.NewRunner(env), SpawnCommand: awsManagerConnectionSpawn(store, manager), Native: options.awsNative,
	})
	if err != nil {
		return runtime, err
	}
	admission := awsconsole.Options{Store: store, Resolve: awsFullAuthContext(tokens),
		Guard: func(r *http.Request, a auth.Context, _ string) error { return policy.managedWrite(r, a) }}
	if disabled {
		runtime.handler, err = awsconsole.New(admission, func(operation string, w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
			refuseAWSConsole(store, operation, w, r, a, params["id"])
		})
	} else {
		var project aws.EC2ListProjector
		if enabled, _ := lookupEnvFrom(options.Environment)(awsEC2WorkerSwitch); enabled == "1" {
			project = selectedAWSEC2Projector(packages, dir)
		}
		runtime.handler, err = composeBuiltinAWSConsole(awsConsoleOptions{
			admission: admission, runtime: runtime, events: bus, home: home, environment: env, ec2ListProjector: project,
		})
	}
	return runtime, err
}

func refuseAWSConsole(store *state.Store, operation string, w http.ResponseWriter, r *http.Request, a auth.Context, id string) {
	ctx := r.Context()
	if operation == "discover" || operation == "createAccount" {
		if err := aws.RequireSetupAuthority(ctx, a.EffectiveUser); err != nil {
			awsconsole.Problem(w, r, err)
			return
		}
	}
	if id != "" {
		need := "discover"
		switch operation {
		case "updateAccount", "deleteAccount":
			need = "configure"
		case "eksImport":
			need = "eks_import"
		}
		if err := aws.CheckAccount(ctx, store, a.EffectiveUser, id, need, nil); err != nil {
			awsconsole.Problem(w, r, err)
			return
		}
	}
	if operation == "eksImport" {
		if err := access.NewGrantsRepo(store).CheckGlobal(ctx, a.EffectiveUser, access.Kubernetes, access.Admin,
			"importing an EKS kubeconfig creates a Kubernetes cluster entry — requires kubernetes:Admin"); err != nil {
			awsconsole.Problem(w, r, err)
			return
		}
	}
	awsconsole.WriteJSON(w, r, http.StatusNotImplemented, core.Problem{
		Code: "feature_disabled", Message: "AWS Console is disabled in this edition",
	})
}
func dispatchAWS(next http.Handler, runtime *awsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime.handler.Handles(r) {
			runtime.handler.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
