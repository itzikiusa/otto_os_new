package githttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// A unit identity probe, not a production proof implementation or proof verdict.
type bindingProofProbe struct{}

func (*bindingProofProbe) CheckPRAllowed(context.Context, string, gitservice.CreatePrRequest) error {
	return errors.New("unit identity probe")
}
func (*bindingProofProbe) AfterPRCreated(context.Context, gitservice.Repo, uint64, gitservice.CreatePrRequest, gitservice.CIStatus) error {
	return errors.New("unit identity probe")
}

func TestBorrowProviderBindingKeepsActualAuthorityAndClonesOptions(t *testing.T) {
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	owner, e := identity.New(db).Create(ctx, "owner", "unused", "Owner", false)
	if e != nil {
		t.Fatal(e)
	}
	other, e := identity.New(db).Create(ctx, "other", "unused", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(db).Create(ctx, "Owned", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	store := gitservice.NewStore(db)
	credentials := secrets.NewFileStore(t.TempDir())
	proof := &bindingProofProbe{}
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	var guards atomic.Int64
	policy := NewPolicy(db, func(*http.Request, auth.Context, string) error {
		guards.Add(1)
		return core.Error{Kind: core.Forbidden, Detail: "actual guard probe denies route"}
	})
	h, e := New(Options{Store: store, Workspaces: workspaces.New(db), Secrets: credentials, Events: bus, Policy: policy, Proof: proof, LocalOptions: gitservice.Options{Environment: []string{"GIT_CONFIG_NOSYSTEM=1"}}, Resolve: func(*http.Request) (auth.Context, error) { return auth.Automation(owner, "unit identity"), nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	b := h.BorrowProviderBinding()
	if b.Store != store || b.Context.Store != store || b.Context.Secrets != credentials || b.Proof != proof || b.Context.RefreshRemote == nil {
		t.Fatal("actual borrowed services replaced", b)
	}
	b.LocalOptions.Environment[0] = "changed"
	if h.o.LocalOptions.Environment[0] != "GIT_CONFIG_NOSYSTEM=1" {
		t.Fatal("borrowed options alias host environment")
	}
	if e := b.Context.CanEditWorkspace(ctx, auth.Automation(owner, "workflow"), ws.ID); e != nil {
		t.Fatal(e)
	}
	if e := b.Context.CanEditWorkspace(ctx, auth.Automation(other, "workflow"), ws.ID); e == nil {
		t.Fatal("borrowed actual workspace authority bypassed")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/git/repos", nil))
	if w.Code != 403 || guards.Load() != 1 {
		t.Fatal("binding altered route guard", w.Code, w.Body.String(), guards.Load())
	}
}
