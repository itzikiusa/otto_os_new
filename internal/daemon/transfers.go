package daemon

import (
	"context"
	"errors"
	"net/http"
	"os"
	"otto/internal/auth"
	transfer "otto/internal/clickhousetransfer"
	"otto/internal/clickhousetransferhttp"
	"otto/internal/core"
	"otto/internal/netguard"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Host choices for additive transfer jobs only. The explicit artifact budget
// arrives from configuration; none of these changes the three source routes.
const transferURLTimeout = 30 * time.Minute
const transferRetainedJobs = 128
const transferActiveJobs = 2

type transferRuntime struct {
	handler       http.Handler
	service       *transfer.Service
	urls          *transfer.URLTransport
	accountURLs   *transfer.URLTransport
	accountClient *http.Client
	publicClient  *http.Client
	cancel        context.CancelFunc
	once          sync.Once
	closeErr      error
	spoolRoot     string
}

func composeTransfers(parent context.Context, store *state.Store, tokens *auth.Repo, policy authRoutePolicy, database *databaseRuntime, aws *awsRuntime, options BootOptions, spoolMaximum int64) (runtime *transferRuntime, err error) {
	if spoolMaximum <= 0 {
		return nil, errors.New("transfer artifact byte budget must be explicitly positive")
	}
	if parent == nil || store == nil || tokens == nil || database == nil || database.db == nil || aws == nil || aws.service == nil {
		return nil, errors.New("transfer composition requires lifetime, owned state, authentication and actual database/AWS runtimes")
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	if options.Home != nil {
		if selected, ok := options.Home(); ok {
			home = selected
		}
	}
	ctx, cancel := context.WithCancel(parent)
	r := &transferRuntime{cancel: cancel, spoolRoot: filepath.Join(dir, "transfers", "spool")}
	defer func() {
		if err != nil {
			_ = r.Close()
		}
	}()
	r.publicClient = (&netguard.Guard{}).NewClientWithOptions(netguard.ClientOptions{PreserveSignedURLBytes: true, DisableCompression: true})
	r.publicClient.Timeout = transferURLTimeout
	r.urls, err = transfer.NewURLTransport(r.publicClient)
	if err != nil {
		return nil, err
	}
	// Account URLs are generated only by the actual AWS signer after fresh
	// account/bucket authorization. That source supports configured local/VPC
	// endpoints; supplied URL DTOs never select this transport.
	accountTransport := http.DefaultTransport.(*http.Transport).Clone()
	r.accountClient = &http.Client{Transport: accountTransport, Timeout: transferURLTimeout}
	r.accountURLs, err = transfer.NewURLTransport(r.accountClient)
	if err != nil {
		return nil, err
	}
	spools, err := transfer.NewSpooler(r.spoolRoot, spoolMaximum)
	if err != nil {
		return nil, err
	}
	r.service, err = transfer.New(transfer.Options{Database: database.db, AWS: aws.service, Store: store, URLs: r.urls, AccountURLs: r.accountURLs, Spools: spools, Context: ctx, JobLimit: transferRetainedJobs, MaxActive: transferActiveJobs})
	if err != nil {
		return nil, err
	}
	resolve := func(request *http.Request) (auth.Context, error) {
		header := request.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") && !strings.HasPrefix(header, "bearer ") {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return tokens.Authenticate(request.Context(), header[7:])
	}
	authorize := func(request *http.Request, a auth.Context) error {
		agent := a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil
		read := request.Method == "GET" || request.Method == "HEAD" || request.Method == "OPTIONS"
		*request = *request.WithContext(auth.WithRequestCredential(request.Context(), auth.RequestCredential{Agent: agent, RootWithheld: agent && !read}))
		return policy.managedWrite(request, a)
	}
	r.handler, err = clickhousetransferhttp.New(clickhousetransferhttp.Options{Service: r.service, Database: database.db, Store: store, Resolve: resolve, Authorize: authorize, Home: home})
	if err != nil {
		return nil, err
	}
	return r, nil
}
func (r *transferRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.cancel()
		if r.service != nil {
			r.closeErr = r.service.Close()
		}
		if r.urls != nil {
			r.closeErr = errors.Join(r.closeErr, r.urls.Close())
		}
		if r.accountURLs != nil {
			r.closeErr = errors.Join(r.closeErr, r.accountURLs.Close())
		}
		if r.accountClient != nil {
			r.accountClient.CloseIdleConnections()
		}
		if r.publicClient != nil {
			r.publicClient.CloseIdleConnections()
		}
	})
	return r.closeErr
}

var transferRoutes = []string{
	"/api/v1/connections/:id/db/transfers/formats", "/api/v1/connections/:id/db/transfers/capabilities", "/api/v1/connections/:id/db/transfers/import", "/api/v1/connections/:id/db/transfers/export", "/api/v1/connections/:id/db/transfers/upload",
	"/api/v1/db/transfers/:job_id", "/api/v1/db/transfers/:job_id/cancel",
}

// Dispatch passes the original writer through. The actual streaming adapter's
// Unwrap chain retains ResponseController read/write deadlines and aborts.
func dispatchTransfers(next http.Handler, runtime *transferRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, pattern := range transferRoutes {
			if matchedRoute(r.URL.EscapedPath(), pattern) {
				telemetryrequest.SelectedRoute(r, pattern)
				runtime.handler.ServeHTTP(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
