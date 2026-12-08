package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/activityhttp"
	"otto/internal/activityruntime"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/proof"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"sync"
)

type activityFullOptions struct {
	Proof         *proof.Service
	GitStore      daemonGitStore
	Notifications *notifications.Service
	Events        *events.Bus
	Environment   []string
	GitOptions    daemonGitOptions
}

// The full runtime owns only its HTTP admission, activity service and queued
// proof gate. Shared manager, Proof/Git repositories, notices, bus and state
// remain borrowed and must outlive this owner.
type activityFullRuntime struct {
	http    *activitySummaryRuntime
	service *activityruntime.Service
	gate    *activityruntime.ProofGate
	once    sync.Once
}

func composeActivityFull(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, o activityFullOptions) (*activityFullRuntime, error) {
	if parent == nil {
		return nil, errors.New("activity full requires lifetime")
	}
	admission, e := composeActivitySummary(parent, store, tokens, policy, manager)
	if e != nil {
		return nil, e
	}
	gate, e := activityruntime.NewProofGate(newDaemonActivityProofGateOptions(parent, store, o))
	if e != nil {
		admission.Close()
		return nil, e
	}
	service, e := activityruntime.NewService(activityruntime.ServiceOptions{Lifecycle: parent, Store: store, Manager: manager, Events: o.Events, ProofGate: gate, Notifications: o.Notifications})
	if e != nil {
		admission.Close()
		gate.Close(context.Background())
		return nil, e
	}
	leaf, e := activityhttp.NewFull(activityhttp.FullOptions{Options: activityhttp.Options{Store: store, Manager: manager, Resolve: admission.resolve, Guard: activitySummaryGuard(policy)}, Service: service})
	if e != nil {
		admission.Close()
		service.Close(context.Background())
		gate.Close(context.Background())
		return nil, e
	}
	admission.handler = leaf
	return &activityFullRuntime{http: admission, service: service, gate: gate}, nil
}
func (r *activityFullRuntime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.http.ServeHTTP(w, q)
}
func (r *activityFullRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() { r.http.Close(); r.service.Close(context.Background()); r.gate.Close(context.Background()) })
	return nil
}
func dispatchActivityFull(next http.Handler, runtime *activityFullRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime != nil && activityhttp.Handles(r.URL.EscapedPath()) {
			runtime.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
