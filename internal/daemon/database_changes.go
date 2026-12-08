package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/databasechanges"
	"otto/internal/databasechangeshttp"
	"otto/internal/mcp/caller"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strings"
)

// databaseChangesRuntime owns reviewed rollout and request lifetimes, borrowing
// the application's one DBViewer/Store. DBViewer separately joins native leases.
type databaseChangesRuntime struct {
	service *databasechanges.Service
	http    *borrowedHTTP
}
type databaseChangesAuthKey struct{}

func composeDatabaseChanges(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, database *databaseRuntime) (*databaseChangesRuntime, error) {
	if parent == nil || store == nil || !tokens.UsesStore(store) || policy.store != store || policy.grants == nil || !policy.grants.UsesStore(store) || database == nil || database.db == nil || database.handlerOptions.Store != store || database.handlerOptions.DB != database.db {
		return nil, errors.New("database changes requires actual shared database, state, authentication, grants and lifetime")
	}
	dir, e := ownedStateDirectory(parent, store)
	if e != nil {
		return nil, e
	}
	if e = refuseValidationOnly(dir); e != nil {
		return nil, e
	}
	service, e := databasechanges.New(databasechanges.Options{Store: store, Explorer: database.db, Authenticator: tokens, Lifecycle: parent})
	if e != nil {
		return nil, e
	}
	fail := func(err error) (*databaseChangesRuntime, error) {
		_ = service.Close(context.Background())
		return nil, err
	}
	// Recovery classifies interrupted rows once before any route is exposed; SQL
	// is never replayed. The same service/DBViewer is then lent to the handler.
	if _, e = service.Recover(parent); e != nil {
		return fail(e)
	}
	authenticate := awsFullAuthContext(tokens)
	resolve := func(r *http.Request) (auth.Context, error) {
		a, ok := r.Context().Value(databaseChangesAuthKey{}).(auth.Context)
		if !ok {
			var err error
			a, err = authenticate(r)
			if err != nil {
				return a, err
			}
		}
		human := caller.IsHuman(a)
		read := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions
		*r = *r.WithContext(auth.WithRequestCredential(r.Context(), auth.RequestCredential{Agent: !human, RootWithheld: !human && !read}))
		return a, nil
	}
	leaf, e := databasechangeshttp.New(databasechangeshttp.Options{Store: store, Service: service, Resolve: resolve, ReadOnlyGuard: policy.managedWrite})
	if e != nil {
		return fail(e)
	}
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route, _, matched := databasechangeshttp.Match(r.URL.EscapedPath())
		if !matched {
			leaf.ServeHTTP(w, r)
			return
		}
		a, err := resolve(r)
		if err != nil {
			WriteProblem(w, err)
			return
		}
		if !scratchPathAllowed(r.URL.EscapedPath()) {
			w.WriteHeader(404)
			return
		}
		allowed := false
		for _, method := range strings.Split(route.Methods, ",") {
			allowed = allowed || r.Method == method
		}
		// Source route_layer wraps method fallback too. Handler extraction and
		// workflow checks are skipped for 405, while auth/feature policy still run.
		if !allowed {
			if a.MCPOnly {
				WriteProblem(w, forbidden("mcp-restricted token: only /mcp/http and /mcp/otto-tools/invoke are permitted"))
				return
			}
			write := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
			if write && route.Template == "/api/v1/database-changes/{id}/approve" && !caller.IsHuman(a) {
				WriteProblem(w, forbidden("an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"))
				return
			}
			if err = policy.managedWrite(r, a); err != nil {
				WriteProblem(w, err)
				return
			}
			if a.Scope != nil {
				detail := "share token is scoped to a single session"
				if a.Scope.OTPPending {
					detail = "share requires email-OTP verification"
				}
				WriteProblem(w, forbidden(detail))
				return
			}
			if err = policy.grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Database, access.View, "requires database:view"); err != nil {
				WriteProblem(w, err)
				return
			}
		}
		leaf.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), databaseChangesAuthKey{}, a)))
	})
	owned, e := newBorrowedHTTP(parent, guarded)
	if e != nil {
		return fail(e)
	}
	return &databaseChangesRuntime{service: service, http: owned}, nil
}
func (r *databaseChangesRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.http.Close()
	return r.service.Close(context.Background())
}
func dispatchDatabaseChanges(next http.Handler, runtime *databaseChangesRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route, _, ok := databasechangeshttp.Match(r.URL.EscapedPath()); ok && runtime != nil {
			telemetryrequest.SelectedRoute(r, route.Template)
			runtime.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
