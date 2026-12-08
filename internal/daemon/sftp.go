package daemon

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/sftpservice"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"strings"
)

// sftpHTTPRuntime owns accepted requests and the source service/pool. The
// connection repository, authorization and credentials remain App borrowers.
type sftpHTTPRuntime struct {
	service *sftpservice.Service
	http    *borrowedHTTP
	repo    *connectionsrepo.ConnectionsRepo
	policy  connectionshttp.Policy
}

var sftpRoutes = []authRoute{
	{"/api/v1/connections/:id/sftp/list", []string{"GET", "HEAD"}},
	{"/api/v1/connections/:id/sftp/read", []string{"GET", "HEAD"}},
	{"/api/v1/connections/:id/sftp/download", []string{"POST"}},
	{"/api/v1/connections/:id/sftp/upload", []string{"POST"}},
	{"/api/v1/connections/:id/sftp/mkdir", []string{"POST"}},
	{"/api/v1/connections/:id/sftp/remove", []string{"POST"}},
	{"/api/v1/connections/:id/sftp/rename", []string{"POST"}},
	{"/api/v1/connections/:id/sftp/transfers", []string{"GET", "HEAD", "POST"}},
	{"/api/v1/connections/:id/sftp/transfers/:transfer/cancel", []string{"POST"}},
}

func matchSFTP(path string) (authRoute, bool) {
	for _, route := range sftpRoutes {
		if matchedRoute(path, route.path) {
			return route, true
		}
	}
	return authRoute{}, false
}
func composeSFTP(ctx context.Context, store *state.Store, repo *connectionsrepo.ConnectionsRepo, policy connectionshttp.Policy, grants *access.GrantsRepo, resolve func(*http.Request) (auth.Context, error), protect func(http.Handler) http.Handler, tmp string, home *string, options BootOptions) (*sftpHTTPRuntime, error) {
	if ctx == nil || store == nil || repo == nil || repo.Pool() != store || policy == nil || grants == nil || !grants.UsesStore(store) || resolve == nil || protect == nil {
		return nil, errors.New("SFTP requires actual shared connection repositories, policy, resolver, store and lifetime")
	}
	service, e := sftpservice.New(sftpservice.Options{Repo: repo, Policy: policy, Pool: options.SFTPPool, TempDir: tmp, Resolve: resolve, Lifecycle: ctx, Home: home, HomeSet: true})
	if e != nil {
		return nil, e
	}

	// Reuse the actual mountFeatures auth -> scratch protector. Source feature
	// policy is a separate layer ahead of Path/JSON and method fallback; the
	// handler then applies its own workspace/resource/role gates unchanged.
	guarded := protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, matched := matchSFTP(r.URL.EscapedPath()); matched {
			a, err := resolve(r)
			if err != nil {
				WriteProblem(w, err)
				return
			}
			segments := strings.Split(r.URL.EscapedPath(), "/")
			// feature_guard.resource_route uses the URI segment before Path extraction.
			enforced, err := policy.Enforced(r.Context(), segments[4])
			if err != nil {
				WriteProblem(w, err)
				return
			}
			need := access.Edit
			if enforced || r.Method == http.MethodGet || r.Method == http.MethodHead {
				need = access.View
			}
			if err = grants.CheckGlobal(r.Context(), a.EffectiveUser, access.Connections, need, "requires connections:"+need.String()); err != nil {
				WriteProblem(w, err)
				return
			}
		}
		service.ServeHTTP(w, r)
	}))

	owned, e := newBorrowedHTTP(ctx, guarded)
	if e != nil {
		_ = service.Close(context.Background())
		return nil, e
	}
	return &sftpHTTPRuntime{service: service, http: owned, repo: repo, policy: policy}, nil
}
func (s *sftpHTTPRuntime) Close() error {
	if s == nil {
		return nil
	}
	s.http.Close()
	return s.service.Close(context.Background())
}
func dispatchSFTP(next http.Handler, s *sftpHTTPRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if route, ok := matchSFTP(r.URL.EscapedPath()); ok && s != nil {
			telemetryrequest.SelectedRoute(r, originalSelectedTemplate(route.path))
			s.http.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
