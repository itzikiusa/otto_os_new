package githttp

import (
	"strings"
	"testing"
)

func TestStaticPathMethodMismatchNeverFallsBackToAccountIDRoute(t *testing.T) {
	f := fixtureHTTP(t)
	got := request(t, f, "PATCH", "/api/v1/git/accounts/test", `{}`, "")
	if got.Code != 405 || got.Header().Get("Allow") != "POST" {
		t.Fatalf("static routing=%d allow=%s body=%s", got.Code, got.Header().Get("Allow"), got.Body.String())
	}
}
func TestImplementedGitRoutesAreUniqueAndMatchSourceContract(t *testing.T) {
	f := fixtureHTTP(t)
	source := map[string]bool{}
	for _, key := range strings.Split(strings.TrimSpace(sourceGitRouteMatrix), "\n") {
		source[key] = true
	}
	seen := map[string]bool{}
	for _, route := range f.handler.routes {
		key := route.method + " " + route.pattern
		if seen[key] {
			t.Fatalf("duplicate route %s", key)
		}
		seen[key] = true
		if !source[key] {
			t.Fatalf("route absent from source Git contract: %s", key)
		}
	}
	if len(seen) != len(source) {
		t.Fatalf("missing source method/path pairs: implemented=%d source=%d", len(seen), len(source))
	}
	t.Logf("implemented source method/path pairs: %d", len(seen))
}

// Source otto-git router method/path matrix, traced in docs/parity/git.md.
const sourceGitRouteMatrix = `GET /api/v1/git/accounts
POST /api/v1/git/accounts
PATCH /api/v1/git/accounts/{id}
DELETE /api/v1/git/accounts/{id}
GET /api/v1/git/accounts/{id}/remote-repos
POST /api/v1/git/accounts/{id}/test
POST /api/v1/git/accounts/test
GET /api/v1/git/repos
GET /api/v1/workspaces/{id}/repos
POST /api/v1/workspaces/{id}/repos
POST /api/v1/workspaces/{id}/repos/detect
PATCH /api/v1/repos/{id}
DELETE /api/v1/repos/{id}
GET /api/v1/repos/{id}/status
GET /api/v1/repos/{id}/overview
GET /api/v1/repos/{id}/branches
GET /api/v1/repos/{id}/refs
GET /api/v1/repos/{id}/cleanup-base
PUT /api/v1/repos/{id}/cleanup-base
GET /api/v1/repos/{id}/log
GET /api/v1/repos/{id}/stashes
GET /api/v1/repos/{id}/head/remotes
GET /api/v1/repos/{id}/worktrees
POST /api/v1/repos/{id}/worktrees/remove
POST /api/v1/repos/{id}/worktrees/prune
GET /api/v1/repos/{id}/worktrees/status
GET /api/v1/repos/{id}/submodules
POST /api/v1/repos/{id}/submodules/update
POST /api/v1/repos/{id}/fetch
GET /api/v1/repos/{id}/diff
POST /api/v1/repos/{id}/stage
POST /api/v1/repos/{id}/unstage
POST /api/v1/repos/{id}/discard
POST /api/v1/repos/{id}/commit
POST /api/v1/repos/{id}/push
POST /api/v1/repos/{id}/push/preflight
GET /api/v1/repos/{id}/push-target
POST /api/v1/repos/{id}/pull
POST /api/v1/repos/{id}/checkout
POST /api/v1/repos/{id}/cherry-pick
POST /api/v1/repos/{id}/revert
POST /api/v1/repos/{id}/branch
POST /api/v1/repos/{id}/branch/rename
POST /api/v1/repos/{id}/branch/delete
POST /api/v1/repos/{id}/branch/update-to-upstream
POST /api/v1/repos/{id}/tag
POST /api/v1/repos/{id}/tag/push
POST /api/v1/repos/{id}/tag/delete
POST /api/v1/repos/{id}/api-collections/pull
POST /api/v1/repos/{id}/api-collections/push
POST /api/v1/repos/{id}/stash
POST /api/v1/repos/{id}/merge
POST /api/v1/repos/{id}/merge/preview
GET /api/v1/repos/{id}/merge/status
POST /api/v1/repos/{id}/merge/abort
POST /api/v1/repos/{id}/merge/commit
GET /api/v1/repos/{id}/stashes/{sha}
POST /api/v1/repos/{id}/branches/delete
GET /api/v1/repos/{id}/conflict
POST /api/v1/repos/{id}/conflict/resolve
GET /api/v1/repos/{id}/collaborators
GET /api/v1/repos/{id}/prs
POST /api/v1/repos/{id}/prs
GET /api/v1/repos/{id}/prs/{number}
PATCH /api/v1/repos/{id}/prs/{number}
GET /api/v1/repos/{id}/prs/{number}/diff
POST /api/v1/repos/{id}/prs/{number}/comments
PATCH /api/v1/repos/{id}/prs/{number}/comments/{cid}
DELETE /api/v1/repos/{id}/prs/{number}/comments/{cid}
POST /api/v1/repos/{id}/prs/{number}/comments/{cid}/resolve
PUT /api/v1/repos/{id}/prs/{number}/comments/{cid}/reactions/{key}
DELETE /api/v1/repos/{id}/prs/{number}/comments/{cid}/reactions/{key}
POST /api/v1/repos/{id}/prs/{number}/approve
DELETE /api/v1/repos/{id}/prs/{number}/approve
POST /api/v1/repos/{id}/prs/{number}/merge
POST /api/v1/repos/{id}/prs/{number}/decline
POST /api/v1/repos/{id}/prs/{number}/request-changes
DELETE /api/v1/repos/{id}/prs/{number}/request-changes
GET /api/v1/repos/{id}/prs/{number}/commits
GET /api/v1/repos/{id}/blame
GET /api/v1/repos/{id}/file
POST /api/v1/repos/{id}/stage-hunk
POST /api/v1/repos/{id}/rebase
GET /api/v1/repos/{id}/rebase-preview
GET /api/v1/repos/{id}/pull-mode
GET /api/v1/repos/{id}/remotes
POST /api/v1/repos/{id}/remotes
GET /api/v1/repos/{id}/commit-config
GET /api/v1/repos/{id}/reflog
GET /api/v1/repos/{id}/rebase/plan
POST /api/v1/repos/{id}/rebase/plan
POST /api/v1/repos/{id}/rebase/skip
POST /api/v1/repos/{id}/worktrees
POST /api/v1/repos/{id}/worktrees/setup
GET /api/v1/repos/{id}/bisect
POST /api/v1/repos/{id}/bisect
GET /api/v1/repos/{id}/prs/{number}/checks
PUT /api/v1/repos/{id}/prs/{number}/reviewers`
