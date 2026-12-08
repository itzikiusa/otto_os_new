package backupgit

import (
	"context"
	"encoding/json"
	"testing"
)

func TestBackupGitTypesAndAuditContextWithoutGitService(t *testing.T) {
	t.Parallel()
	called := false
	ctx := WithMutationAudit(context.Background(), func(context.Context, string, string, any) {
		called = true
	})
	audit, ok := ctx.Value(mutationAuditKey{}).(MutationAudit)
	if !ok || audit == nil {
		t.Fatal("expected MutationAudit stored in context")
	}
	audit(ctx, "export", "repo", nil)
	if !called {
		t.Fatal("MutationAudit callback did not run")
	}
	raw, err := json.Marshal(StatusResult{Status: GitStatus{RepoPath: "/repo", Remotes: []string{"origin"}}})
	if err != nil || len(raw) == 0 {
		t.Fatalf("marshal StatusResult failed: %s err=%v", raw, err)
	}
}
