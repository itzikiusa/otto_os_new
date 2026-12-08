package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/improve"
	"otto/internal/mcp/caller"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/review"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
)

// These are captured host dependencies, not request fields. Review borrows the
// existing database turn service/Orchestrator, Proof (and its Memory owner),
// Issues pool and live usage budgets. It never constructs another runner.
type reviewHostOptions struct {
	Home, TempDir string
	Library       *contextengine.Library
	Git           daemonGitStore
	GitOptions    daemonGitOptions
	Database      *databaseRuntime
	Proof         *proofRuntime
	Issues        *issuesRuntime
	Usage         *usageRuntime
	Secrets       secrets.SecretStore
}

// Close fences/joins accepted HTTP extraction and response writes, then all
// review runtime work (including queued learning) before borrowed teardown.
type reviewHTTPHandler interface {
	http.Handler
	Handles(*http.Request) bool
}

type reviewRuntime struct {
	repo     *review.Repository
	runtime  *review.Runtime
	feedback *improve.FeedbackService
	handler  reviewHTTPHandler
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	closed   bool
	requests sync.WaitGroup
	once     sync.Once
	closeErr error
}

func composeReview(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, manager *sessionmanager.Manager, providers *meta.Registry, bus *events.Bus, o reviewHostOptions) (*reviewRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || tokens == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || manager == nil || providers == nil || bus == nil || !filepath.IsAbs(o.Home) || o.Library == nil || !filepath.IsAbs(o.Library.Root) || o.Git == nil || !o.Git.UsesStore(store) || nilAPIClientDependency(o.Secrets) || o.Database == nil || o.Database.assistant == nil || o.Database.assistant.turns == nil || o.Database.orchestrator == nil || o.Database.orchestrator.orchestrator == nil || o.Proof == nil || o.Proof.service == nil || o.Proof.ctx == nil || o.Proof.ctx.Err() != nil || !o.Proof.memory.available(store) || o.Issues == nil || o.Issues.repo == nil || o.Issues.clients == nil || o.Issues.ctx == nil || o.Issues.ctx.Err() != nil || o.Usage == nil || o.Usage.engine == nil || o.Usage.budgets == nil || !o.Usage.budgets.UsesStore(store) || o.Usage.ctx == nil || o.Usage.ctx.Err() != nil {
		return nil, errors.New("Review composition requires actual same-state lifetime, auth, manager, registry, events, library, Git, secrets, shared turns/Orchestrator, Proof/Memory, Issues and live usage")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	resolver, e := providerresolve.New(store, providers)
	if e != nil {
		return nil, e
	}
	producer, e := improve.NewRealProposalProducer(o.Database.orchestrator.orchestrator)
	if e != nil {
		return nil, e
	}
	feedback, e := improve.NewFeedbackService(improve.FeedbackOptions{Store: store, Events: bus, Home: o.Home, LibraryRoot: o.Library.Root, Producer: producer})
	if e != nil {
		return nil, e
	}
	temp := o.TempDir
	if temp == "" {
		temp = os.TempDir()
	}
	if !filepath.IsAbs(temp) {
		return nil, errors.New("Review requires an absolute captured temp directory")
	}
	ctx, cancel := context.WithCancel(parent)
	r := &reviewRuntime{repo: review.NewRepository(store), feedback: feedback, ctx: ctx, cancel: cancel}
	r.runtime, e = review.NewRuntime(ctx, newDaemonReviewRuntimeOptions(store, r.repo, manager, providers, resolver, bus, feedback, temp, o))
	if e != nil {
		cancel()
		return nil, e
	}
	handler, e := review.NewHTTP(review.HTTPOptions{Runtime: r.runtime, Budget: o.Usage.budgets, PRServices: review.PRServices{Secrets: o.Secrets, Issues: o.Issues.repo, Clients: o.Issues.clients},
		Resolve: func(request *http.Request) (auth.Context, error) {
			if a, ok := request.Context().Value(resolvedFeatureKey{}).(auth.Context); ok {
				return a, nil
			}
			header := request.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
				return auth.Context{}, core.Error{Kind: core.Unauthorized}
			}
			return tokens.Authenticate(request.Context(), header[7:])
		},
		Guard: func(request *http.Request, a auth.Context, pattern string) error {
			// policy.rs route_class: only settings writes and the structural approve
			// gate are Admin here. Decline is ordinary; do not invent a human-only tag.
			write := request.Method != "GET" && request.Method != "HEAD" && request.Method != "OPTIONS"
			admin := pattern == "/api/v1/settings/pr-review" || pattern == "/api/v1/settings/pr-review/presets" || pattern == "/api/v1/pr-review-comments/{cid}/approve"
			if write && admin && !caller.IsHuman(a) {
				return forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this")
			}
			return policy.managedWrite(request, a)
		}})
	if e != nil {
		cancel()
		_ = r.runtime.Close(context.Background())
		return nil, e
	}
	var ok bool
	r.handler, ok = handler.(reviewHTTPHandler)
	if !ok {
		cancel()
		_ = r.runtime.Close(context.Background())
		return nil, errors.New("Review HTTP lacks its actual source route matcher")
	}
	return r, nil
}

func (r *reviewRuntime) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		writeJSON(w, request, 503, core.Problem{Code: "upstream", Message: "upstream: Review service shutting down"})
		return
	}
	r.requests.Add(1)
	r.mu.Unlock()
	defer r.requests.Done()
	originalBody, originalWriter := request.Body, w
	ctx, cancel := context.WithCancel(request.Context())
	lifeDone := make(chan struct{})
	stopLife := context.AfterFunc(r.ctx, func() { defer close(lifeDone); cancel() })
	ioDone := make(chan struct{})
	stopIO := context.AfterFunc(ctx, func() {
		defer close(ioDone)
		_ = http.NewResponseController(originalWriter).SetReadDeadline(time.Now())
		_ = http.NewResponseController(originalWriter).SetWriteDeadline(time.Now())
		if originalBody != nil {
			_ = originalBody.Close()
		}
	})
	defer func() {
		if !stopLife() {
			<-lifeDone
		}
		if !stopIO() {
			<-ioDone
		}
		cancel()
	}()
	r.handler.ServeHTTP(w, request.WithContext(ctx))
}
func (r *reviewRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		r.requests.Wait()
		r.closeErr = r.runtime.Close(context.Background())
	})
	return r.closeErr
}

// Dispatch exactly the source templates, preserving method rejection and raw
// escaped IDs for the Review leaf. Separate legacy Proof routes fall through.
func dispatchReview(next http.Handler, owner *reviewRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if owner != nil && owner.handler.Handles(r) {
			owner.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
