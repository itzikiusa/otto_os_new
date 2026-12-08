package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbhttp"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"otto/internal/sqlast"
	"otto/internal/sshruntime"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// These are explicit host design budgets for the Go/Rust syntax boundary,
// not source performance measurements or substitute SQL implementations.
const databaseSyntaxRequestTimeout = 30 * time.Second
const databaseSyntaxIdleTimeout = 30 * time.Second
const databaseSyntaxQueueCapacity = 8
const databaseReaperInterval = 5 * time.Minute

type databaseRuntime struct {
	handler        http.Handler
	handlerOptions dbhttp.Options
	assistant      *databaseAssistantRuntime
	orchestrator   *orchestratorRuntime
	db             *dbviewer.Service
	syntax         *sqlast.Client
	workerClose    func() error
	cancel         context.CancelFunc
	background     sync.WaitGroup
	once           sync.Once
	closeErr       error
}

func databaseWorkerPath(options BootOptions) (string, error) {
	path := options.SQLWorkerPath
	if path == "" {
		executable, err := os.Executable()
		if err != nil {
			return "", err
		}
		path = filepath.Join(filepath.Dir(executable), "otto-sql-ast")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("SQL worker path must be absolute")
	}
	return path, nil
}
func composeDatabase(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, options BootOptions) (runtime *databaseRuntime, err error) {
	if parent == nil || store == nil || tokens == nil {
		return nil, errors.New("database composition requires lifetime, owned state and actual authentication")
	}
	path, err := databaseWorkerPath(options)
	if err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	secrets := options.Secrets
	if secrets == nil {
		secrets = ownedCredentials(dir)
	}
	ctx, cancel := context.WithCancel(parent)
	r := &databaseRuntime{cancel: cancel}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	r.syntax, err = sqlast.NewClient(sqlast.ClientOptions{Executable: path, RequestTimeout: databaseSyntaxRequestTimeout, IdleTimeout: databaseSyntaxIdleTimeout, QueueCapacity: databaseSyntaxQueueCapacity, Start: options.sqlWorkerStart})
	if err != nil {
		return nil, err
	}
	registry, workerClose, err := composeDatabaseRegistry(parent, store, r.syntax, options)
	if err != nil {
		return nil, err
	}
	r.workerClose = workerClose
	r.db, err = dbviewer.New(store, dbviewer.Options{Registry: registry, Secrets: secrets, Parser: r.syntax, SSH: sshruntime.Options{}})
	if err != nil {
		return nil, err
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		credential, e := tokens.Authenticate(request.Context(), header[7:])
		if e != nil {
			return credential, e
		}
		agent := credential.ManagedSessionID != nil || credential.MCPSessionID != nil || credential.MCPOnly || credential.Scope != nil
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && !read}))
		return credential, databaseManagedWrite(policy, request, credential)
	}
	// Agent consumers are attached by the host after the concrete database exists.
	confirmedWrite := func(user identity.User, connection connectionsrepo.Connection, statement string) {
		// dbhttp invokes this source best-effort hook asynchronously. Admit the
		// actual audit operation when it starts; a retired runtime cannot write late.
		run, release, e := r.db.AdmitOperation(context.Background())
		if e != nil {
			return
		}
		defer release()
		preview := []rune(statement)
		if len(preview) > 512 {
			preview = preview[:512]
		}
		raw, e := json.Marshal(map[string]string{"environment": connection.Environment.String(), "statement": string(preview)})
		if e != nil {
			return
		}
		detail := json.RawMessage(raw)
		_, e = audit.New(store).Insert(run, audit.NewAuditEntry{UserID: &user.ID, Action: "db.write_confirmed", Target: &connection.Name, Detail: &detail})
		if e != nil && options.Logger != nil {
			options.Logger.Warn("confirmed database write audit failed", "error", e)
		}
	}
	r.handlerOptions = dbhttp.Options{Store: store, DB: r.db, Resolve: resolve, OnConfirmedWrite: confirmedWrite}
	r.handler, err = dbhttp.New(r.handlerOptions)
	if err != nil {
		return nil, err
	}
	r.background.Add(1)
	go func() {
		defer r.background.Done()
		tick := time.NewTicker(databaseReaperInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				tunnels := r.db.ReapIdle()
				handles := r.db.ReapIdleHandles(ctx)
				if options.Logger != nil && (tunnels > 0 || handles > 0) {
					options.Logger.Info("database idle resources reaped", "tunnels", tunnels, "handles", handles)
				}
			}
		}
	}()
	return r, nil
}

// Close joins service work before the parser and borrowed store can disappear.
// It never reports success merely because a request stopped waiting.
func (r *databaseRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.cancel()
		r.background.Wait()
		if r.db != nil {
			r.closeErr = r.db.Close(context.Background())
		}
		if r.workerClose != nil {
			r.closeErr = errors.Join(r.closeErr, r.workerClose())
		}
		if r.assistant != nil {
			r.closeErr = errors.Join(r.closeErr, r.assistant.Close())
		}
		if r.orchestrator != nil {
			r.orchestrator.Close()
		}
		if r.closeErr == nil && r.syntax != nil {
			r.closeErr = r.syntax.Close()
		}
	})
	return r.closeErr
}

func (r *databaseRuntime) attachOrchestrator(runtime *orchestratorRuntime) error {
	if runtime == nil || runtime.drafter == nil {
		return errors.New("database orchestrator must be concrete")
	}
	r.orchestrator = runtime
	r.handlerOptions.Drafter = runtime.drafter
	handler, err := dbhttp.New(r.handlerOptions)
	if err != nil {
		return err
	}
	r.handler = handler
	return nil
}

func (r *databaseRuntime) attachAssistant(assistant *databaseAssistantRuntime) error {
	if assistant == nil || assistant.assistant == nil || assistant.public == nil {
		return errors.New("database assistant must be concrete")
	}
	r.assistant = assistant
	r.handlerOptions.Assistant = assistant.assistant
	handler, err := dbhttp.New(r.handlerOptions)
	if err != nil {
		return err
	}
	r.handler = handler
	return nil
}

// The frozen personal_agent_policy.rs512-514 explicitly permits these three
// non-mutating POST templates for readonly sessions. All other methods/routes
// retain the shared managed-write guard; DB feature/resource/query gates still
// run in the concrete adapter/service after this request-credential guard.
func databaseManagedWrite(policy authRoutePolicy, r *http.Request, a auth.Context) error {
	if r.Method == http.MethodPost {
		for _, pattern := range []string{"/api/v1/connections/:id/db/schema/children", "/api/v1/connections/:id/db/schema/counts", "/api/v1/connections/:id/db/object", "/api/v1/connections/:id/db/mcp-query"} {
			if matchedRoute(r.URL.EscapedPath(), pattern) {
				return nil
			}
		}
	}
	return policy.managedWrite(r, a)
}

var databaseRoutes = []string{
	"/api/v1/connections/:id/db/assist", "/api/v1/connections/:id/db/assist/:aid", "/api/v1/connections/:id/db/assist/:aid/summary", "/api/v1/connections/:id/db/explain-with-agent",
	"/api/v1/db/multi-run/plan", "/api/v1/db/multi-runs", "/api/v1/db/multi-runs/:rid", "/api/v1/db/multi-runs/:rid/items/:index", "/api/v1/db/multi-runs/:rid/cancel",
	"/api/v1/connections/unsaved/db/test",
	"/api/v1/connections/:id/db/export", "/api/v1/connections/:id/db/export-to-path", "/api/v1/connections/:id/db/import", "/api/v1/connections/:id/db/import-upload",
	"/api/v1/connections/:id/db/test", "/api/v1/connections/:id/db/capabilities", "/api/v1/connections/:id/db/schema", "/api/v1/connections/:id/db/schema/children", "/api/v1/connections/:id/db/schema/counts", "/api/v1/connections/:id/db/search-objects", "/api/v1/connections/:id/db/object", "/api/v1/connections/:id/db/schema-graph",
	"/api/v1/connections/:id/db/query", "/api/v1/connections/:id/db/query-plan", "/api/v1/connections/:id/db/mcp-query", "/api/v1/connections/:id/db/cancel", "/api/v1/connections/:id/db/close", "/api/v1/connections/:id/db/query-status", "/api/v1/connections/:id/db/completion", "/api/v1/connections/:id/db/completion/refresh", "/api/v1/connections/:id/db/nl-to-sql", "/api/v1/connections/:id/db/history", "/api/v1/connections/:id/db/history/:entry", "/api/v1/db/history",
	"/api/v1/workspaces/:wid/db/saved-queries", "/api/v1/db/saved-queries/:qid", "/api/v1/workspaces/:wid/db/dashboards", "/api/v1/db/dashboards/:id", "/api/v1/workspaces/:wid/db/widgets", "/api/v1/db/widgets/:id", "/api/v1/db/widgets/:id/run", "/api/v1/db/mongosh",
}

func dispatchDatabase(next http.Handler, runtime *databaseRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if runtime.assistant != nil && matchedRoute(r.URL.EscapedPath(), "/api/v1/db-assist/:aid/query") {
			telemetryrequest.SelectedRoute(r, "/api/v1/db-assist/:aid/query")
			owned, release, err := runtime.db.AdmitOperation(r.Context())
			if err != nil {
				status, body := core.AsProblem(err)
				writeJSON(w, r, status, body)
				return
			}
			defer release()
			runtime.assistant.public.ServeHTTP(w, r.WithContext(owned))
			return
		}
		for _, pattern := range databaseRoutes {
			if matchedRoute(r.URL.EscapedPath(), pattern) {
				telemetryrequest.SelectedRoute(r, pattern)
				owned, release, err := runtime.db.AdmitOperation(r.Context())
				if err != nil {
					status, body := core.AsProblem(err)
					writeJSON(w, r, status, body)
					return
				}
				defer release()
				runtime.handler.ServeHTTP(w, r.WithContext(owned))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
