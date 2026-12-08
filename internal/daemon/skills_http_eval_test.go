package daemon

import (
	"context"
	"net/http"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillmodel"
	"otto/internal/workspaces"
	"testing"
)

func TestSkillsHostEvalForwardingActual33BindingsAndBorrowedRuntime(t *testing.T) {
	f := newSkillsEvalFixture(t)
	b := f.review.base
	ctx := context.Background()
	eval, e := composeSkillsEval(ctx, b.store, f.review.manager, f.review.providers, b.bus, f.options)
	if e != nil {
		t.Fatal(e)
	}
	defer eval.Close(ctx)
	review, e := composeSkillsReview(ctx, b.store, f.review.manager, f.review.providers, b.bus, f.review.options)
	if e != nil {
		t.Fatal(e)
	}
	defer review.Close(ctx)
	o := skillsHTTPHostOptions{Review: review, Eval: eval.runtime, Golden: eval.golden, Matrices: eval.matrices, Evals: eval.evals}
	policy := authRoutePolicy{store: b.store, grants: access.NewGrantsRepo(b.store)}
	owner, e := composeSkillsHTTP(ctx, b.store, b.tokens, policy, b.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(ctx)
	if len(owner.handler.ActiveBindings()) != 33 {
		t.Fatal("real Eval not forwarded", len(owner.handler.ActiveBindings()))
	}
	h := dispatchSkillsHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), owner)
	for _, binding := range owner.handler.ActiveBindings() {
		status(t, usageHostRequest(h, binding.Method, binding.Pattern, "", ""), 401)
	}
	a, e := b.tokens.Authenticate(ctx, b.token)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(b.store).Create(ctx, "actual eval routes", t.TempDir(), a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	g, e := eval.golden.Create(ctx, ws.ID, "private", skillmodel.GoldenTaskInput{Name: "shared exact repository", Prompt: "never execute", Tags: []string{}}, "manual", nil, nil, a.EffectiveUser.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(h, "GET", "/api/v1/golden-tasks/"+g.ID, "", b.token), 200)
	status(t, usageHostRequest(h, "GET", "/api/v1/workspaces/"+ws.ID+"/skill-evaluations?summary=true", "", b.token), 200)
	status(t, usageHostRequest(h, "GET", "/api/v1/workspaces/"+ws.ID+"/skill-sources", "", b.token), 200)
	if e = owner.Close(ctx); e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(h, "GET", "/api/v1/workspaces/"+ws.ID+"/skill-evaluations", "", b.token), 503)
	if _, e = eval.runtime.List(ctx, a.EffectiveUser, ws.ID); e != nil {
		t.Fatal("HTTP closed borrowed Eval", e)
	}
	if _, e = review.List(ctx, a.EffectiveUser, ws.ID); e != nil {
		t.Fatal("HTTP closed borrowed Review", e)
	}
	o.Eval = nil
	initial, e := composeSkillsHTTP(ctx, b.store, b.tokens, policy, b.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer initial.Close(ctx)
	if len(initial.handler.ActiveBindings()) != 14 {
		t.Fatal("nil Eval changed initial binding set", len(initial.handler.ActiveBindings()))
	}
	fallback := dispatchSkillsHTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), initial)
	status(t, usageHostRequest(fallback, "GET", "/api/v1/workspaces/"+ws.ID+"/skill-evaluations", "", b.token), 418)
}
func TestSkillsHostEvalRejectsForeignStoreAndSameStoreForeignBus(t *testing.T) {
	f := newSkillsEvalFixture(t)
	other := newSkillsEvalFixture(t)
	b := f.review.base
	ctx := context.Background()
	review, e := composeSkillsReview(ctx, b.store, f.review.manager, f.review.providers, b.bus, f.review.options)
	if e != nil {
		t.Fatal(e)
	}
	defer review.Close(ctx)
	eval, e := composeSkillsEval(ctx, b.store, f.review.manager, f.review.providers, b.bus, f.options)
	if e != nil {
		t.Fatal(e)
	}
	defer eval.Close(ctx)
	foreign, e := composeSkillsEval(ctx, other.review.base.store, other.review.manager, other.review.providers, other.review.base.bus, other.options)
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close(ctx)
	o := skillsHTTPHostOptions{Review: review, Eval: foreign.runtime, Golden: eval.golden, Matrices: eval.matrices, Evals: eval.evals}
	policy := authRoutePolicy{store: b.store, grants: access.NewGrantsRepo(b.store)}
	if h, e := composeSkillsHTTP(ctx, b.store, b.tokens, policy, b.bus, o); e == nil || h != nil {
		if h != nil {
			h.Close(ctx)
		}
		t.Fatal("foreign Eval Store accepted")
	}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	manager := sessionmanager.New(sessionsrepo.New(b.store), bus, f.review.providers, sessionmanager.Options{Home: f.options.Home, DataDir: b.dir, Isolated: true})
	defer manager.ShutdownAll(ctx)
	turns := agentrun.NewService(manager)
	defer turns.Close(ctx)
	p, e := proof.New(proof.Options{Store: b.store, Events: bus})
	if e != nil {
		t.Fatal(e)
	}
	options := f.options
	db := databaseBorrowerMetadata(options.Database)
	assistant := *db.assistant
	assistant.turns = turns
	db.assistant = &assistant
	options.Database = db
	options.Proof = p
	differentBus, e := composeSkillsEval(ctx, b.store, manager, f.review.providers, bus, options)
	if e != nil {
		t.Fatal(e)
	}
	defer differentBus.Close(ctx)
	if !differentBus.runtime.UsesStore(b.store) || differentBus.runtime.UsesEvents(b.bus) {
		t.Fatal("sameStore/differentBus fixture invalid")
	}
	o.Eval = differentBus.runtime
	if h, e := composeSkillsHTTP(ctx, b.store, b.tokens, policy, b.bus, o); e == nil || h != nil {
		if h != nil {
			h.Close(ctx)
		}
		t.Fatal("same Store foreign Eval bus accepted")
	}
}
