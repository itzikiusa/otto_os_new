package designassist

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
	"otto/internal/textutil"
	"path/filepath"
	"strings"
	"sync"
)

type VariantsRequest struct {
	Prompt     string          `json:"prompt"`
	N          *uint64         `json:"n,omitempty"`
	References []string        `json:"references"`
	Selection  json.RawMessage `json:"selection"`
	Provider   *string         `json:"provider"`
	Providers  []string        `json:"providers"`
	Model      *string         `json:"model"`
	Directions []string        `json:"directions"`
}

var variantDirections = [][2]string{
	{"defaults", "Follow the team rules and the brand kit closely — the safe, on-brand take."},
	{"explore", "EXPLORE: deliberately ignore the team's soft preferences and try a bolder, unexpected direction (still valid, on-brand tokens, accessible)."},
	{"calm", "A calmer, more minimal take: fewer elements, more whitespace, quieter colour."},
	{"story", "A story-driven take: stronger narrative hierarchy and a clear flow from problem to action."},
}

func (r *Runtime) StartVariants(ctx context.Context, user identity.User, id string, req VariantsRequest) (VariantRun, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return VariantRun{}, e
	}
	defer done()
	prompt, e := cleanPrompt(req.Prompt)
	if e != nil {
		return VariantRun{}, e
	}
	n := uint64(3)
	if req.N != nil {
		n = *req.N
	}
	if n == 0 || n > designhall.MaxVariants {
		return VariantRun{}, invalid(fmt.Sprintf("n must be 1..=%d", designhall.MaxVariants))
	}
	selection, e := cleanSelection(req.Selection)
	if e != nil {
		return VariantRun{}, e
	}
	a, e := r.loadEditable(ctx, user, id, auth.Editor)
	if e != nil {
		return VariantRun{}, e
	}
	head, base, e := r.o.Design.HeadContent(ctx, a)
	if e != nil {
		return VariantRun{}, e
	}
	adapter, e := AdapterFor(a.Format, base)
	if e != nil {
		return VariantRun{}, e
	}
	runID := core.NewID()
	guard, e := r.registry.tryBusy(a.ID, "variants:"+runID)
	if e != nil {
		return VariantRun{}, e
	}
	transferred := false
	defer func() {
		if !transferred {
			guard.Close()
		}
	}()
	ws, e := r.o.Workspaces.Get(ctx, a.WorkspaceID)
	if e != nil {
		return VariantRun{}, e
	}
	defaultProvider := r.o.Resolver.ResolveOrFallback(ctx, &ws, req.Provider, "design_assist")
	assembled, e := r.assemble(ctx, user, a, append([]string{}, req.References...), prompt, selection, Variant)
	if e != nil {
		return VariantRun{}, e
	}
	// WorkFile already applies the source lexical confine_join policy. After
	// AdapterFor rejected binary formats its grandparent is the artifact root.
	work := r.o.Design.WorkFile(a)
	if work == nil {
		return VariantRun{}, invalid("unsafe artifact id " + a.ID)
	}
	root := filepath.Join(filepath.Dir(filepath.Dir(*work)), "variants", runID)
	jobs := []turnJob{}
	turns := []Turn{}
	for k := uint64(1); k <= n; k++ {
		direction := variantDirections[(k-1)%uint64(len(variantDirections))]
		label, text := direction[0], direction[1]
		if len(req.Directions) > 0 {
			text = textutil.ClipChars(strings.TrimSpace(req.Directions[(k-1)%uint64(len(req.Directions))]), 300)
			label = designhall.DesignLearnSlug(text)
			if label == "" {
				label = fmt.Sprintf("direction-%d", k)
			}
		}
		provider := defaultProvider
		if len(req.Providers) > 0 {
			p := req.Providers[(k-1)%uint64(len(req.Providers))]
			provider = r.o.Resolver.ResolveOrFallback(ctx, &ws, &p, "design_assist")
		}
		dir := filepath.Join(root, fmt.Sprint(k))
		agent, e := materialize(dir, adapter, nil, base, runID)
		if e != nil {
			return VariantRun{}, e
		}
		if e = writeContext(dir, assembled); e != nil {
			return VariantRun{}, e
		}
		if e = r.o.Trust.Ensure(provider, rustutf8.Lossy([]byte(dir))); e != nil {
			slog.Warn("design variant trust", "provider", provider, "error", e)
		}
		branch := designhall.VariantBranchName(runID, k)
		fullPrompt := BuildPrompt(PromptInput{UserPrompt: prompt, Mode: Variant, Title: a.Title, Studio: a.Studio, Adapter: adapter, Direction: &VariantDirection{Label: label, Text: text, K: k, N: n}, References: assembled.Offered, Rules: assembled.Rules, Selection: selection})
		turnID := core.NewID()
		turn := newTurn(turnID, a, Variant, branch, &label, provider, &head.ID, assembled.Offered, assembled.Rules)
		// Source publishes each starting turn during preflight. A later IO failure
		// can leave these history entries without a job; never relabel them success.
		r.registry.put(turn)
		r.emitTurn(turn)
		turns = append(turns, turn)
		jobs = append(jobs, turnJob{runtime: r, ws: ws, user: user, artifact: a, turnID: turnID, mode: Variant, branch: branch, direction: ptr(label), provider: provider, model: copyPtr(req.Model), adapter: adapter, dir: dir, agentPath: agent, baseDoc: append([]byte(nil), base...), baseSource: adapter.Source(base), baseVersion: ptr(head.ID), prompt: fullPrompt, userPrompt: prompt, offered: cloneOffered(assembled.Offered), ruleKeys: append([]string{}, turn.TeamRules...), brand: append(json.RawMessage(nil), assembled.Brand...), selection: append(json.RawMessage(nil), selection...)})
	}
	ownerCtx, finish, e := r.admit(context.WithoutCancel(ctx))
	if e != nil {
		return VariantRun{}, e
	}
	transferred = true
	go func() {
		defer finish()
		defer guard.Close()
		results := make([]Turn, len(jobs))
		var children sync.WaitGroup
		for i, job := range jobs {
			children.Add(1)
			go func(i int, job turnJob) { defer children.Done(); results[i] = r.runJob(ownerCtx, job, guard.claim) }(i, job)
		}
		children.Wait()
		ids := events.List[string]{}
		failed := uint64(0)
		for _, turn := range results {
			if turn.Status == "done" {
				if turn.VersionID != nil {
					ids = append(ids, *turn.VersionID)
				}
			} else {
				failed++
			}
		}
		_, _ = r.o.Events.Publish(events.DesignVariantsReady{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, RunID: runID, BaseVersionID: ptr(head.ID), VersionIDs: ids, Failed: failed})
	}()
	return VariantRun{RunID: runID, ArtifactID: a.ID, BaseVersionID: ptr(head.ID), Status: "running", Versions: []designhall.DesignVersion{}, Turns: turns}, nil
}
func (r *Runtime) ListVariantRuns(ctx context.Context, user identity.User, id string) ([]VariantRun, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return nil, e
	}
	defer done()
	a, e := r.loadEditable(ctx, user, id, auth.Viewer)
	if e != nil {
		return nil, e
	}
	versions, e := r.o.Design.Store().VersionsOnBranchPrefix(ctx, a.ID, designhall.VariantPrefix)
	if e != nil {
		return nil, e
	}
	signals, e := r.o.Design.Store().ListSignals(ctx, nil, &a.ID, ptr("variant_accepted"), nil, 1000)
	if e != nil {
		return nil, e
	}
	accepted := map[string]string{}
	for _, s := range signals {
		payload, _ := orderedjson.Decode(s.Payload)
		run, ok := field(payload, "run_id").(string)
		if ok && s.VersionID != nil {
			accepted[run] = *s.VersionID
		}
	}
	busy := r.registry.busyOf(a.ID)
	live := r.registry.turnsFor(a.ID)
	runs := []VariantRun{}
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		run, _, ok := designhall.ParseVariantBranch(v.Branch)
		if !ok {
			continue
		}
		found := -1
		for j := range runs {
			if runs[j].RunID == run {
				found = j
				break
			}
		}
		if found >= 0 {
			runs[found].Versions = append([]designhall.DesignVersion{v}, runs[found].Versions...)
		} else if len(runs) < 10 {
			item := VariantRun{RunID: run, ArtifactID: a.ID, BaseVersionID: copyPtr(v.ParentVersionID), Versions: []designhall.DesignVersion{v}, Turns: []Turn{}}
			if id, ok := accepted[run]; ok {
				item.AcceptedVersionID = ptr(id)
			}
			runs = append(runs, item)
		}
	}
	if busy != nil {
		if run, ok := strings.CutPrefix(*busy, "variants:"); ok {
			found := false
			for _, item := range runs {
				if item.RunID == run {
					found = true
					break
				}
			}
			if !found {
				runs = append([]VariantRun{{RunID: run, ArtifactID: a.ID, BaseVersionID: copyPtr(a.HeadVersionID), Versions: []designhall.DesignVersion{}, Turns: []Turn{}}}, runs...)
			}
		}
	}
	for i := range runs {
		item := &runs[i]
		prefix := designhall.VariantRunPrefix(item.RunID)
		for _, turn := range live {
			if strings.HasPrefix(turn.Branch, prefix) {
				item.Turns = append(item.Turns, cloneTurn(turn))
			}
		}
		item.Status = "ready"
		if item.AcceptedVersionID != nil {
			item.Status = "accepted"
		} else if busy != nil && *busy == "variants:"+item.RunID {
			item.Status = "running"
		}
	}
	return runs, nil
}
func (r *Runtime) AcceptVariant(ctx context.Context, user identity.User, id, version string, force bool) (VariantAcceptResponse, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return VariantAcceptResponse{}, e
	}
	defer done()
	a, e := r.loadEditable(ctx, user, id, auth.Editor)
	if e != nil {
		return VariantAcceptResponse{}, e
	}
	if busy := r.registry.busyOf(a.ID); busy != nil {
		return VariantAcceptResponse{}, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("an agent is still working on this artifact (%s); accept once it finished", *busy)}
	}
	out, e := r.o.Design.AcceptVariant(ctx, a.ID, version, designhall.UserAuthor(user.ID), force)
	if e != nil {
		return VariantAcceptResponse{}, e
	}
	r.spawn(ctx, func(ctx context.Context) {
		if _, e := r.runLearningPass(ctx, a.WorkspaceID); e != nil {
			slog.Warn("design learning pass after a variant accept failed", "error", e)
		}
	})
	rejected := []string{}
	for _, v := range out.Rejected {
		rejected = append(rejected, v.ID)
	}
	return VariantAcceptResponse{Artifact: out.Saved.Artifact, Version: out.Saved.Version, RunID: out.RunID, AcceptedVersionID: out.Accepted.ID, RejectedVersionIDs: rejected}, nil
}
