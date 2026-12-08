//go:build !otto_git_plugin_only

package daemon

import (
	"otto/internal/githttp"
	"testing"
)

func TestWorkflowGitBorrowUsesExistingApplicationServices(t *testing.T) {
	f := integrated(t, nil)
	original := f.app.git.(*githttp.Handler).BorrowProviderBinding()
	host := borrowWorkflowGit(f.app.git)
	if f.app.proof == nil || f.app.memory == nil || f.app.proof.memory != f.app.memory || original.Proof != f.app.proof.service {
		t.Fatal("Git and Workflow must borrow the application's actual shared Proof/Memory authority")
	}

	if host == nil || host.Store != original.Store || host.ProviderContext.Store != original.Store || host.ProviderContext.Secrets != original.Context.Secrets || host.Proof != original.Proof || host.ProviderContext.RefreshRemote == nil || host.ProviderContext.CanEditWorkspace == nil {
		t.Fatal("workflow Git services were reconstructed or omitted")
	}
	if borrowWorkflowGit(nil) != nil {
		t.Fatal("missing Git handler became a fabricated host")
	}
}
