//go:build darwin || linux

package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"otto/internal/codexapp"
	"otto/internal/spa"
)

type freshPackageCodex struct {
	*packageSavedCodex
	prepare func(context.Context, SavedThreadCreateSpec) (PreparedSavedCodex, error)
}

func newFreshSavedThreadPackage(ctx context.Context, plugins *spa.FirstPartyPluginUI, opts SavedThreadFreshCodexOptions) (SavedThreadProvider, SavedThreadStarter, error) {
	if plugins == nil || !filepath.IsAbs(opts.TempDir) || opts.PrepareCodex == nil || opts.PrepareFreshCodex == nil {
		return nil, nil, errors.New("installed Threads Create requires verified selection and trusted Create and Resume preparation")
	}
	provider := &freshPackageCodex{
		packageSavedCodex: &packageSavedCodex{life: ctx, plugins: plugins, options: opts.SavedThreadPackageOptions},
		prepare:           opts.PrepareFreshCodex,
	}
	return provider, provider, nil
}

func (a *freshPackageCodex) Create(ctx context.Context, spec SavedThreadCreateSpec, admit func() error) (SavedThreadConnection, error) {
	if admit == nil || spec.Provider != "codex" || spec.AccessMode != "approval-required" ||
		spec.ID == "" || spec.Owner == "" || spec.Workspace == "" || spec.NativeThreadID != "" || !filepath.IsAbs(spec.CWD) {
		return nil, continuationConflict("invalid installed Codex Create routing")
	}
	selected, ok := a.plugins.ResolveActive("threads")
	if !ok || selected.Worker.Path == "" {
		return nil, continuationConflict("installed Threads worker is unavailable")
	}
	pin := selected.Worker
	authorize := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, ok := a.plugins.ResolveActive("threads")
		if !ok || current.Worker != pin {
			return continuationConflict("selected Threads worker changed")
		}
		return admit()
	}
	if err := authorize(); err != nil {
		return nil, err
	}
	// Prove this selection can later resume without sending identity, path,
	// model, account or prompt data from the request to the worker.
	probe := codexPlanFacts{CWD: "/", ThreadID: "otto-codex-capability-probe", Approval: "untrusted", Sandbox: "read-only"}
	wire, err := encodeSavedCodexPlan(probe)
	if err != nil {
		return nil, err
	}
	frame, err := callSelectedSavedPlanner(ctx, a.options.TempDir, pin, wire)
	if err != nil {
		return nil, err
	}
	if _, err := acceptSavedCodexPlan(frame, probe); err != nil {
		return nil, err
	}
	prepared, err := a.prepare(ctx, spec)
	if err != nil {
		return nil, continuationConflict("structured Codex transport could not be prepared")
	}
	if !filepath.IsAbs(prepared.Program) || prepared.CWD != spec.CWD || prepared.Version == "" || len(prepared.Environment) == 0 {
		return nil, continuationConflict("prepared Codex transport changed Create routing")
	}
	if err := authorize(); err != nil {
		return nil, err
	}

	life, cancel := context.WithCancel(a.life)
	stopStartupCancel := context.AfterFunc(ctx, cancel)
	client, err := codexapp.Open(life, codexapp.Options{Program: prepared.Program, Dir: prepared.CWD, Args: prepared.Args,
		Env: prepared.Environment, ClientName: "otto", ClientVersion: prepared.Version, ExperimentalAPI: true, IncomingBuffer: 128})
	if err != nil {
		stopStartupCancel()
		cancel()
		return nil, continuationConflict("structured Codex handshake failed")
	}
	keep := false
	defer func() {
		stopStartupCancel()
		if !keep {
			cancel()
			_ = client.Close()
		}
	}()

	params := map[string]any{"cwd": spec.CWD, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "sandbox": "read-only"}
	if spec.Model != "" {
		params["model"] = spec.Model
	}
	var reply freshCodexStartReply
	if err := client.CallChecked(ctx, "thread/start", params, &reply, savedCodexWriteLease(authorize)); err != nil {
		return nil, savedCodexBoundaryError(err, "provider refused to create the conversation")
	}
	if !validFreshCodexStartReply(reply, spec) {
		return nil, continuationConflict("provider did not acknowledge the expected new Codex conversation")
	}
	if !stopStartupCancel() || ctx.Err() != nil || life.Err() != nil {
		return nil, continuationConflict("new conversation request was cancelled")
	}
	spec.NativeThreadID = reply.Thread.ID
	spec.Model = reply.Model
	keep = true
	return freshPackageCodexConnection{&packageSavedCodexConnection{
		client: client, cancel: cancel, saved: spec.SavedThreadResume, plugins: a.plugins, worker: pin,
	}}, nil
}

type freshPackageCodexConnection struct{ *packageSavedCodexConnection }

func (c freshPackageCodexConnection) CreatedModel() string { return c.saved.Model }

type freshCodexStartReply struct {
	Thread struct {
		ID        string                `json:"id"`
		CWD       string                `json:"cwd"`
		Ephemeral bool                  `json:"ephemeral"`
		Status    struct{ Type string } `json:"status"`
		Turns     []struct{}            `json:"turns"`
	} `json:"thread"`
	CWD               string `json:"cwd"`
	Model             string `json:"model"`
	ModelProvider     string `json:"modelProvider"`
	ApprovalPolicy    string `json:"approvalPolicy"`
	ApprovalsReviewer string `json:"approvalsReviewer"`
	Sandbox           struct {
		Type          string `json:"type"`
		NetworkAccess bool   `json:"networkAccess"`
	} `json:"sandbox"`
}

func validFreshCodexStartReply(reply freshCodexStartReply, spec SavedThreadCreateSpec) bool {
	thread := reply.Thread
	return strings.TrimSpace(thread.ID) != "" && len(thread.ID) <= 256 && thread.ID != spec.ID &&
		!thread.Ephemeral && thread.CWD == spec.CWD && reply.CWD == spec.CWD &&
		thread.Status.Type == "idle" && len(thread.Turns) == 0 && reply.Model != "" && reply.ModelProvider != "" &&
		(spec.Model == "" || spec.Model == reply.Model) && reply.ApprovalPolicy == "untrusted" &&
		reply.ApprovalsReviewer == "user" && reply.Sandbox.Type == "readOnly" && !reply.Sandbox.NetworkAccess
}
