package auth

import (
	"errors"
	"otto/internal/core"
	"testing"
	"time"
)

// Rust Result::Err never contains the newly generated credential. Go callers
// must receive the same zero-valued result when persistence fails.
func TestFailedMintsDoNotReturnCredentials(t *testing.T) {
	r, _, _, _ := fixture(t)
	raw, e := r.Issue(bg, "absent-user")
	if e == nil || raw != "" {
		t.Errorf("session persistence failure returned credential=%v err=%v", raw != "", e)
	}
	raw, e = r.IssueImpersonationToken(bg, "absent-user", "target", time.Minute)
	if e == nil || raw != "" {
		t.Errorf("impersonation persistence failure returned credential=%v err=%v", raw != "", e)
	}
	raw, id, e := r.IssueVaultReviewerToken(bg, "absent-user", nil, "session", "workspace")
	if e == nil || raw != "" || id != "" {
		t.Errorf("reviewer persistence failure returned credential=%v id=%q err=%v", raw != "", id, e)
	}
}

// Source wraps failure to begin/commit repository transactions in Internal,
// while preserving deliberate domain errors from inside the transaction.
func TestMCPTransactionAdmissionFailureIsInternal(t *testing.T) {
	r, s, u, _ := fixture(t)
	if e := s.Writer.Close(); e != nil {
		t.Fatal(e)
	}
	_, _, e := r.IssueMCPTokenWithScope(bg, u, nil, UnrestrictedMCPScope())
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Internal {
		t.Errorf("mint admission: %T %v", e, e)
	}
	_, e = r.RotateMCPToken(bg, "missing")
	if !errors.As(e, &ce) || ce.Kind != core.Internal {
		t.Errorf("rotate admission: %T %v", e, e)
	}
}

// A present empty list is Some(empty), even when its Go backing slice is nil.
// It must remain [] through persistence; null would widen the scope to all tools.
func TestMCPPresentEmptyToolListNeverWidens(t *testing.T) {
	r, _, u, _ := fixture(t)
	var tools []string
	scope := MCPScope{Tools: &tools, AllowWrites: true}
	if scope.DenyReason("list_repos", false, nil) == nil {
		t.Fatal("precondition: present empty set must deny")
	}
	raw, info, e := r.IssueMCPTokenWithScope(bg, u, nil, scope)
	if e != nil {
		t.Fatal(e)
	}
	if info.Scope.DenyReason("list_repos", false, nil) == nil {
		t.Fatal("mint metadata widened")
	}
	resolved := mustAuth(t, r, raw)
	if resolved.MCPScope.Tools == nil || resolved.MCPScope.DenyReason("list_repos", false, nil) == nil {
		t.Error("persisted empty tools became unrestricted")
	}
	list, e := r.ListMCPTokens(bg)
	if e != nil {
		t.Fatal(e)
	}
	if len(list) != 1 || list[0].Scope.Tools == nil || list[0].Scope.DenyReason("list_repos", false, nil) == nil {
		t.Error("listed empty tools became unrestricted")
	}
	rotated, e := r.RotateMCPToken(bg, info.ID)
	if e != nil || rotated == nil {
		t.Fatal(rotated, e)
	}
	resolved = mustAuth(t, r, rotated.Token)
	if resolved.MCPScope.Tools == nil || resolved.MCPScope.DenyReason("list_repos", false, nil) == nil {
		t.Error("rotated empty tools became unrestricted")
	}
}
