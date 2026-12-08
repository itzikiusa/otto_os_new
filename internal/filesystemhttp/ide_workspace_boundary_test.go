package filesystemhttp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secretpaths"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type stubWorkspaceRepoPathLister struct {
	paths map[string][]string
	err   error
}

func (s stubWorkspaceRepoPathLister) ListWorkspaceRepoPaths(_ context.Context, workspaceID string) ([]string, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.paths[workspaceID], nil
}

func TestIDEProjectPolicyInstalledAndNeutralRepoPathBoundary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "ide-boundary.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	home := t.TempDir()
	wsRoot := filepath.Join(home, "workspace-root")
	repoRoot := filepath.Join(home, "registered-repo")
	outsiderRoot := filepath.Join(home, "outsider-root")
	for _, dir := range []string{wsRoot, repoRoot, outsiderRoot} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	canonWS, err := canonicalIDE(wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	canonRepo, err := canonicalIDE(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	canonOutsider, err := canonicalIDE(outsiderRoot)
	if err != nil {
		t.Fatal(err)
	}

	users := identity.New(store)
	owner, err := users.Create(ctx, "ide-owner", "unused", "IDE Owner", false)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := users.Create(ctx, "ide-viewer", "unused", "IDE Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	wsRepo := workspaces.New(store)
	ws, err := wsRepo.Create(ctx, "Workspace", wsRoot, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wsRepo.SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	protected := secretpaths.NewProtectedSet(secretpaths.Env{Home: home, DataDir: filepath.Join(home, "data"), LogDir: filepath.Join(home, "logs")})

	// 1. Installed Git repo-path lister authorizes both workspace root and registered repo root,
	// preserving Viewer read-only vs Editor write checks and denying unrelated roots.
	installed := NewIDEProjectPolicy(store, stubWorkspaceRepoPathLister{
		paths: map[string][]string{ws.ID: {repoRoot}},
	})
	if err := installed(ctx, owner, canonWS, protected, true); err != nil {
		t.Fatalf("owner workspace write denied: %v", err)
	}
	if err := installed(ctx, owner, canonRepo, protected, true); err != nil {
		t.Fatalf("owner registered repo write denied: %v", err)
	}
	if err := installed(ctx, viewer, canonRepo, protected, false); err != nil {
		t.Fatalf("viewer registered repo read denied: %v", err)
	}
	var coreErr core.Error
	if err := installed(ctx, viewer, canonRepo, protected, true); !errors.As(err, &coreErr) || coreErr.Kind != core.Forbidden {
		t.Fatalf("viewer registered repo write expected forbidden, got %v", err)
	}
	if err := installed(ctx, owner, canonOutsider, protected, false); !errors.As(err, &coreErr) || coreErr.Kind != core.Forbidden {
		t.Fatalf("outsider root expected forbidden, got %v", err)
	}

	// 2. Neutral / absent Git runtime (explicit or omitted variadic) preserves workspace root
	// access cleanly while denying unregistered external repo roots with typed Forbidden.
	for name, policy := range map[string]ideProjectPolicy{
		"explicit-neutral": NewIDEProjectPolicy(store, NewNeutralWorkspaceRepoPathLister()),
		"omitted-default":  NewIDEProjectPolicy(store),
	} {
		t.Run(name, func(t *testing.T) {
			if err := policy(ctx, owner, canonWS, protected, true); err != nil {
				t.Fatalf("workspace root write denied under neutral lister: %v", err)
			}
			if err := policy(ctx, viewer, canonWS, protected, false); err != nil {
				t.Fatalf("workspace root read denied under neutral lister: %v", err)
			}
			var gotErr core.Error
			if err := policy(ctx, owner, canonRepo, protected, false); !errors.As(err, &gotErr) || gotErr.Kind != core.Forbidden {
				t.Fatalf("unregistered repo root expected forbidden under neutral lister, got %v", err)
			}
		})
	}

	// 3. Lister failures propagate directly without granting access.
	sentinel := errors.New("repo lister unavailable")
	failing := NewIDEProjectPolicy(store, stubWorkspaceRepoPathLister{err: sentinel})
	if err := failing(ctx, owner, canonRepo, protected, false); !errors.Is(err, sentinel) {
		t.Fatalf("expected lister error propagation, got %v", err)
	}
}
