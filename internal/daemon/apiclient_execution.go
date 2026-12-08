package daemon

import (
	"context"
	"errors"

	"otto/internal/apiclient"
	"otto/internal/apiclient/scripts"
	"otto/internal/apiclienthttp"
	"otto/internal/connectionaccess"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/sqlast"
	"otto/internal/sshruntime"
	"otto/internal/state"
)

// Configuration is host-owned. HTTP jobs cannot select a helper executable,
// launcher, policy or scratch grant. The matcher borrows the existing syntax
// owner; each script uses a fresh confined child of the same owned artifact.
type apiClientExecutionOptions struct {
	ScriptWorkerPath string
	Matcher          sqlast.RegexMatcher
	OpenAPIExporter  func(context.Context, apiclient.Collection, []apiclient.Request) (map[string]any, error)
	StepEvaluator    apiclient.StepEvaluator
	CurlImporter     func(context.Context, string) (apiclient.ParsedCurl, error)
	PersistentWorker *apiclienthttp.PersistentPackageWorkerSession
	Edition          *apiClientEdition
	LookupEnv        func(string) (string, bool)
}

func (r *apiClientRuntime) composeExecution(store *state.Store, secretStore secrets.SecretStore, guard *netguard.Guard, supplied []apiClientExecutionOptions) (err error) {
	if len(supplied) > 1 {
		return errors.New("API-client accepts one execution configuration")
	}
	var options apiClientExecutionOptions
	if len(supplied) == 1 {
		options = supplied[0]
	}
	if !r.edition.Enabled {
		// Preserve only the shared HTTP core executor borrowed by workflows
		// api_run; skip API-client scripts, SSH tunnels, and automation engine.
		r.executor, err = apiclient.NewExecutorWithOptions(r.repo, secretStore, r.bus, apiclient.ExecutorOptions{Guard: guard, Matcher: options.Matcher})
		return err
	}
	if options.ScriptWorkerPath != "" {
		scratch, err := ownedAPIScriptDirectory(r.ctx, store)
		if err != nil {
			return err
		}
		r.scripts, err = scripts.NewConfined(scripts.ConfinedOptions{Executable: options.ScriptWorkerPath, TemporaryDirectory: scratch})
		if err != nil {
			return err
		}
	}
	authority, err := connectionaccess.New(store)
	if err != nil {
		return err
	}
	r.tunnels, err = apiclient.NewTunnels(r.ctx, store, authority, sshruntime.Options{})
	if err != nil {
		return err
	}
	r.executor, err = apiclient.NewExecutorWithOptions(r.repo, secretStore, r.bus, apiclient.ExecutorOptions{Guard: guard, Scripts: r.scripts, Matcher: options.Matcher, StepEvaluator: options.StepEvaluator, Tunnels: r.tunnels})
	if err != nil {
		return err
	}
	r.automations, err = apiclient.NewAutomationEngine(r.ctx, r.executor)
	return err
}
