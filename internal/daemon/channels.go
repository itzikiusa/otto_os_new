package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"

	"otto/internal/access"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/channelshttp"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/mcp/caller"
	"otto/internal/runwithotto"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// Hooks borrow actual host services; absence never advertises availability.
type channelsHostOptions struct {
	Run      *runwithotto.Runtime
	Swarm    channels.ChannelSwarmTrigger
	Workflow channels.ChannelWorkflowTrigger
	Improver channels.InteractionImprover
	Telegram channels.TelegramReceiveOptions
	Slack    channels.SlackReceiveOptions
}

// The public webhook bridge deliberately has no receiving-only triggers or
// improver. Both bridges borrow one manager and share admission and credentials.
type channelsRuntime struct {
	ctx                  context.Context
	cancel               context.CancelFunc
	store                *state.Store
	bus                  *events.Bus
	secrets              secrets.SecretStore
	transports           *channels.Transports
	health               *channels.ListenerHealth
	admission            *channels.InboundAdmission
	bridge, publicBridge *channels.Bridge
	mirror, publicMirror *channels.Mirror
	handler              *channelshttp.Handler
	public               *channelshttp.PublicHandler
	supervisor           *channels.ChannelSupervisor
	notifier             *channels.ChannelNotifier
	hooks                channelsHostOptions
	options              BootOptions
	dir, rootID          string
	startup              sync.Mutex
	started, closed      bool
	once                 sync.Once
}

func channelsAdminWrite(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return false
	}
	// Source classifies the matched test route, not a dynamic channel whose
	// literal name happens to be "test". Resolve runs before the scoped-token
	// rejection, so it must use the same shape as the later matched guard.
	parts := strings.Split(path, "/")
	return !(method == http.MethodPost && len(parts) == 8 &&
		parts[1] == "api" && parts[2] == "v1" && parts[3] == "workspaces" &&
		parts[4] != "" && parts[5] == "integrations" && parts[6] != "" && parts[7] == "test")
}
func composeChannels(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, bus *events.Bus, automation *automationRuntime, options BootOptions, hooks channelsHostOptions) (r *channelsRuntime, err error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || bus == nil || !manager.DependenciesMatch(store, bus) || automation == nil || automation.ctx == nil || automation.ctx.Err() != nil || automation.delivery == nil || !automation.delivery.UsesStore(store) || !automation.transports.Ready() || nilAPIClientDependency(automation.secrets) {
		return nil, errors.New("channels composition requires actual same-state auth, policy, manager, events and shared automation transports/secrets")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	for _, hook := range []any{hooks.Swarm, hooks.Workflow, hooks.Improver} {
		if hook != nil && nilAPIClientDependency(hook) {
			return nil, errors.New("channels requires concrete optional host hooks")
		}
	}
	if hooks.Run != nil && !hooks.Run.UsesStore(store) {
		return nil, errors.New("channels Run hook must use the actual shared state")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	environment := options.Environment
	if environment == nil {
		environment = os.Environ()
	}
	environment = append([]string(nil), environment...)
	var home *string
	for _, item := range environment {
		if value, ok := strings.CutPrefix(item, "HOME="); ok {
			home = &value
			break
		}
	}
	if options.Home != nil {
		value, ok := options.Home()
		home = nil
		if ok {
			home = &value
		}
	}
	selectedHome := ""
	if home != nil {
		selectedHome = *home
	}
	lookup := capturedMCPLookup(environment, selectedHome)
	var loom *string
	if value, ok := lookup("OTTO_LOOM_ENV"); ok {
		loom = &value
	}
	ctx, cancel := context.WithCancel(parent)
	r = &channelsRuntime{ctx: ctx, cancel: cancel, store: store, bus: bus, secrets: automation.secrets, transports: automation.transports, health: channels.NewListenerHealth(), admission: channels.NewInboundAdmission(), hooks: hooks, options: options, dir: dir}
	defer func() {
		if err != nil {
			r.Close()
		}
	}()
	// Source resolves the first root exactly once; a failed list is onboarding.
	if users, e := identity.New(store).List(ctx); e == nil {
		for _, user := range users {
			if user.IsRoot {
				r.rootID = user.ID
				break
			}
		}
	}
	if r.rootID != "" {
		r.publicMirror, err = channels.NewMirror(channels.MirrorOptions{Manager: manager, Lifecycle: ctx, Home: home, DataDir: &dir})
		if err != nil {
			return r, err
		}
		r.publicBridge, err = channels.NewBridge(ctx, channels.BridgeOptions{Store: store, Manager: manager, RootUserID: r.rootID, Mirror: r.publicMirror, Admission: r.admission, Health: r.health})
		if err != nil {
			return r, err
		}
		improver := hooks.Improver
		if value, ok := lookup("OTTO_SELF_IMPROVE"); ok && (value == "0" || value == "false" || value == "off") {
			improver = nil
		}
		r.mirror, err = channels.NewMirror(channels.MirrorOptions{Manager: manager, Lifecycle: ctx, Home: home, DataDir: &dir, Improver: improver})
		if err != nil {
			return r, err
		}
		var run channels.ChannelRunTrigger
		if hooks.Run != nil {
			run, err = runwithotto.NewChannelRunTrigger(hooks.Run, r.rootID)
			if err != nil {
				return r, err
			}
		}
		r.bridge, err = channels.NewBridge(ctx, channels.BridgeOptions{Store: store, Manager: manager, RootUserID: r.rootID, Mirror: r.mirror, Admission: r.admission, Health: r.health, Run: run, Swarm: hooks.Swarm, Workflow: hooks.Workflow})
		if err != nil {
			return r, err
		}
	}
	guard := func(request *http.Request, a auth.Context, template string) error {
		if channelsAdminWrite(request.Method, template) && !caller.IsHuman(a) {
			return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
		if !agentpolicy.ReadOnlyRouteAllowed(request.Method, template) {
			return policy.managedWrite(request, a)
		}
		return nil
	}
	authenticate := awsFullAuthContext(tokens)
	resolve := func(request *http.Request) (auth.Context, error) {
		a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context)
		var e error
		if !ok {
			a, e = authenticate(request)
		}
		if e == nil && !a.MCPOnly && channelsAdminWrite(request.Method, request.URL.EscapedPath()) && !caller.IsHuman(a) {
			e = forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
		}
		return a, e
	}
	r.handler, err = channelshttp.New(channelshttp.Options{Lifecycle: ctx, Store: store, Secrets: r.secrets, Roles: access.NewRoleChecker(store), Transports: r.transports, Health: r.health, Directory: r.transports.DirectoryClient(), Home: home, LoomEnv: loom, Resolve: resolve, Guard: guard})
	if err != nil {
		return r, err
	}
	r.public, err = channelshttp.NewPublic(channelshttp.PublicOptions{Lifecycle: ctx, Store: store, Secrets: r.secrets, Bridge: r.publicBridge, Transports: r.transports})
	return r, err
}

func (r *channelsRuntime) Start(ctx context.Context) error {
	if r == nil || ctx == nil {
		return errors.New("channels startup requires owner and context")
	}
	r.startup.Lock()
	defer r.startup.Unlock()
	if r.closed {
		return errors.New("channels runtime is closed")
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := r.ctx.Err(); e != nil {
		return e
	}
	if r.started {
		return nil
	}
	if e := refuseValidationOnly(r.dir); e != nil {
		return e
	}
	if r.rootID == "" {
		r.started = true
		return nil
	}
	n, e := channels.NewChannelNotifier(r.ctx, channels.ChannelNotifierOptions{Store: r.store, Secrets: r.secrets, Events: r.bus, Transports: r.transports})
	if e != nil {
		return e
	}
	s, e := channels.NewChannelSupervisor(r.ctx, channels.ChannelSupervisorOptions{Transports: r.transports, Store: r.store, Secrets: r.secrets, Sink: r.bridge, Admission: r.admission, Health: r.health, Telegram: r.hooks.Telegram, Slack: r.hooks.Slack, Logger: r.options.Logger})
	if e != nil {
		n.Close()
		return e
	}
	r.notifier = n
	r.supervisor = s
	r.started = true
	return nil
}
func (r *channelsRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.startup.Lock()
		defer r.startup.Unlock()
		r.closed = true
		if r.handler != nil {
			r.handler.Close()
		}
		if r.public != nil {
			r.public.Close()
		}
		if r.supervisor != nil {
			r.supervisor.Close()
		}
		if r.bridge != nil {
			r.bridge.Close()
		}
		if r.publicBridge != nil {
			r.publicBridge.Close()
		}
		if r.mirror != nil {
			_ = r.mirror.Close(context.Background())
		}
		if r.publicMirror != nil {
			_ = r.publicMirror.Close(context.Background())
		}
		if r.notifier != nil {
			r.notifier.Close()
		}
		r.cancel()
	})
}
func dispatchChannels(next http.Handler, r *channelsRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if r != nil {
			if r.handler != nil && r.handler.Handles(request) {
				r.handler.ServeHTTP(w, request)
				return
			}
			if r.public != nil && r.public.Handles(request) {
				r.public.ServeHTTP(w, request)
				return
			}
		}
		next.ServeHTTP(w, request)
	})
}
