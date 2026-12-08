package daemon

import (
	"net/http"
	"strings"

	"otto/internal/core"
)

// gitHTTPService narrows the daemon's ownership of the built-in Git HTTP runtime
// so application.go and disabled-edition builds never import otto/internal/githttp.
type gitHTTPService interface {
	Handles(*http.Request) bool
	ServeHTTP(http.ResponseWriter, *http.Request)
	Close()
}

// gitCapabilityAccount is the minimal account projection needed by
// /api/v1/capabilities without importing otto/internal/gitservice in capabilities.go.
type gitCapabilityAccount struct {
	Username string
	Provider string
	HasToken bool
}

// builtinGitDisabled reports whether the built-in Git HTTP runtime and the
// decoupled host Git boundaries should run in neutral/plugin-only mode.
// Default builds (!otto_git_plugin_only with DisableBuiltinGit=false) preserve
// full built-in Git behavior unchanged.
func builtinGitDisabled(options BootOptions) bool {
	return builtinGitEditionDisabled || options.DisableBuiltinGit
}

// builtinGitRouteMatch identifies direct built-in Git HTTP endpoints that must
// fail closed with a typed disabled-runtime refusal when built-in Git is excluded.
// Non-Git routes mounted outside dispatchGit (for example /api/v1/repos/{id}/proof-config
// owned by dispatchProof) are handled before dispatchGit runs.
func builtinGitRouteMatch(escapedPath string) bool {
	if escapedPath == "/api/v1/git/accounts" || strings.HasPrefix(escapedPath, "/api/v1/git/accounts/") || escapedPath == "/api/v1/git/repos" {
		return true
	}
	if strings.HasPrefix(escapedPath, "/api/v1/repos/") {
		return true
	}
	if rest, ok := strings.CutPrefix(escapedPath, "/api/v1/workspaces/"); ok {
		if idx := strings.IndexByte(rest, '/'); idx > 0 {
			tail := rest[idx:]
			return tail == "/repos" || tail == "/repos/detect"
		}
	}
	return false
}

// closeBuiltinGit closes the built-in Git HTTP runtime when mounted.
func closeBuiltinGit(git gitHTTPService) {
	if git != nil {
		git.Close()
	}
}

func dispatchGit(next http.Handler, git gitHTTPService, disabled bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if git != nil {
			if git.Handles(r) {
				git.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if disabled && builtinGitRouteMatch(r.URL.EscapedPath()) {
			writeJSON(w, r, http.StatusServiceUnavailable, core.Problem{
				Code:    "upstream",
				Message: "built-in git runtime is disabled in this edition",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}
