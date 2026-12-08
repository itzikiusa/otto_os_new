// Package workspacehttp ports the workspace and workspace-context HTTP surfaces.
// Daemon admission and actual context engines remain injected dependencies.
package workspacehttp

import (
	"context"
	"errors"
	"net/http"
	"os"

	"otto/internal/auth"
	"otto/internal/workspaces"
)

type Policy interface {
	Authorize(*http.Request, auth.Context, string) error
	Workspace(context.Context, auth.Context, string, auth.Role) error
}
type Options struct {
	Repo    *workspaces.Repo
	Resolve func(*http.Request) (auth.Context, error)
	Policy  Policy
	Home    func() (string, bool)
}
type handler struct{ o Options }

func prepare(o Options, requireRepo bool) (Options, error) {
	if o.Resolve == nil || o.Policy == nil || (requireRepo && o.Repo == nil) {
		return o, errors.New("workspacehttp: repository, authentication resolver and actual request policy are required")
	}
	if o.Home == nil {
		o.Home = func() (string, bool) {
			if value, ok := os.LookupEnv("HOME"); ok {
				return value, true
			}
			return os.LookupEnv("USERPROFILE")
		}
	}
	return o, nil
}

// New ports crates/otto-server/src/routes/workspaces.rs only. Separate
// constructors preserve the source's library/context router dependency boundary.
func New(o Options) (http.Handler, error) {
	var e error
	o, e = prepare(o, true)
	if e != nil {
		return nil, e
	}
	return &handler{o}, nil
}
