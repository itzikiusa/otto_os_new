package provideraccounts

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"otto/internal/accountsrepo"
	"otto/internal/core"
	"otto/internal/serdejson"
)

type Accounts interface {
	Get(context.Context, string, string) (accountsrepo.ProviderAccount, error)
}
type ProcessOutput struct {
	Success bool
	Stdout  []byte
}
type Runner func(context.Context, CommandSpec) (ProcessOutput, error)
type Options struct {
	DataDir   string
	Accounts  Accounts
	Program   func(string) (string, bool)
	Inherited EnvironmentLookup
	Run       Runner
	Now       func() time.Time
}
type StatusResult struct {
	SignedIn bool `json:"signed_in"`
}
type statusKey struct{ owner, account string }
type statusSlot struct {
	mu       sync.Mutex
	at       time.Time
	signedIn bool
	cached   bool
	users    int
}

// Runtime's status cache is scoped to this daemon runtime, shared by requests.
// Construct one Runtime for the application, not one per handler invocation.
type Runtime struct {
	options   Options
	mu        sync.Mutex
	slots     map[statusKey]*statusSlot
	workerMu  sync.Mutex
	closed    bool
	workers   sync.WaitGroup
	closeOnce sync.Once
	joined    chan struct{}
}

func New(options Options) *Runtime {
	if options.Now == nil {
		options.Now = time.Now
	}
	return &Runtime{options: options, slots: make(map[statusKey]*statusSlot), joined: make(chan struct{})}
}
func (r *Runtime) AccountSpec(account accountsrepo.ProviderAccount, args []string) (CommandSpec, error) {
	home, e := AccountHome(filepath.Join(r.options.DataDir, "provider-accounts"), account.ID)
	if e != nil {
		return CommandSpec{}, e
	}
	if e = PrepareHome(home); e != nil {
		return CommandSpec{}, e
	}
	program, ok := "", false
	if r.options.Program != nil {
		program, ok = r.options.Program(account.Provider)
	}
	if !ok {
		return CommandSpec{}, invalid("install this provider CLI before signing in")
	}
	spec := CommandSpec{Program: program, Args: append([]string(nil), args...), Cwd: &home, Env: []EnvVar{}}
	if e = ApplyAccount(&spec, account, home, r.options.Inherited); e != nil {
		return CommandSpec{}, e
	}
	return spec, nil
}
func (r *Runtime) acquire(key statusKey) (*statusSlot, func()) {
	r.mu.Lock()
	if len(r.slots) > 256 {
		for k, s := range r.slots {
			if s.users == 0 {
				delete(r.slots, k)
			}
		}
	}
	slot := r.slots[key]
	if slot == nil {
		slot = &statusSlot{}
		r.slots[key] = slot
	}
	slot.users++
	r.mu.Unlock()
	return slot, func() { r.mu.Lock(); slot.users--; r.mu.Unlock() }
}

// InvalidateStatus is called when sign-in starts, before session creation.
func (r *Runtime) InvalidateStatus(owner, id string) {
	slot, done := r.acquire(statusKey{owner, id})
	defer done()
	slot.mu.Lock()
	slot.cached = false
	slot.mu.Unlock()
}
func (r *Runtime) Status(ctx context.Context, owner, id string) (StatusResult, error) {
	r.workerMu.Lock()
	closed := r.closed
	r.workerMu.Unlock()
	if closed {
		return StatusResult{}, context.Canceled
	}
	if r.options.Accounts == nil {
		return StatusResult{}, core.Error{Kind: core.Internal, Detail: "provider accounts repository is not configured"}
	}
	account, e := r.options.Accounts.Get(ctx, owner, id)
	if e != nil {
		return StatusResult{}, e
	}
	slot, done := r.acquire(statusKey{owner, id})
	defer done()
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.cached && r.options.Now().Sub(slot.at) < 15*time.Second {
		return StatusResult{slot.signedIn}, nil
	}
	args := []string{"login", "status"}
	if account.Provider == "claude" {
		args = []string{"auth", "status"}
	}
	spec, e := r.AccountSpec(account, args)
	if e != nil {
		return StatusResult{}, e
	}
	if r.options.Run == nil {
		return StatusResult{}, core.Error{Kind: core.Upstream, Detail: "could not run the provider sign-in check"}
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// A buffered result lets a late process reap finish after the timeout. The
	// injected runner must honor cancellation and reap its child process.
	type answer struct {
		out ProcessOutput
		err error
	}
	finished := make(chan answer, 1)
	r.workerMu.Lock()
	if r.closed {
		r.workerMu.Unlock()
		return StatusResult{}, context.Canceled
	}
	r.workers.Add(1)
	r.workerMu.Unlock()
	go func() { defer r.workers.Done(); out, e := r.options.Run(runCtx, spec); finished <- answer{out, e} }()
	var out ProcessOutput
	select {
	case result := <-finished:
		if errors.Is(result.err, context.DeadlineExceeded) {
			return StatusResult{}, timeoutError()
		}
		if result.err != nil {
			return StatusResult{}, core.Error{Kind: core.Upstream, Detail: "could not run the provider sign-in check"}
		}
		out = result.out
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return StatusResult{}, timeoutError()
		}
		return StatusResult{}, core.Error{Kind: core.Upstream, Detail: "could not run the provider sign-in check"}
	}
	signedIn := out.Success
	if account.Provider == "claude" {
		var payload map[string]json.RawMessage
		var loggedIn bool
		value, valid := serdejson.ParseValue(out.Stdout)
		signedIn = signedIn && valid == nil && json.Unmarshal(value, &payload) == nil && json.Unmarshal(payload["loggedIn"], &loggedIn) == nil && loggedIn
	}
	slot.signedIn = signedIn
	slot.at = r.options.Now()
	slot.cached = true
	return StatusResult{signedIn}, nil
}
func timeoutError() error {
	return core.Error{Kind: core.Upstream, Detail: "sign-in check timed out; open the provider sign-in terminal"}
}

// Close is an intentional host-lifecycle strengthening: source timeout/drop
// kills the child, while Go must explicitly retain and join its worker before
// the host releases borrowed state. The host first cancels accepted requests;
// Close fences new workers and reports a failed deadline honestly.
func (r *Runtime) Close(ctx context.Context) error {
	r.closeOnce.Do(func() {
		r.workerMu.Lock()
		r.closed = true
		r.workerMu.Unlock()
		go func() { r.workers.Wait(); close(r.joined) }()
	})
	select {
	case <-r.joined:
		return nil
	default:
	}
	select {
	case <-r.joined:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
