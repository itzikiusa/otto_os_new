package product

import (
	"context"
	"os"
	"otto/internal/agentrun"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/swarmrepo"
	"path/filepath"
	"testing"
)

func TestRefinementGeneratedFallbackRecordsOnlyActualCapturedPrivateRoot(t *testing.T) {
	// The actual provider fixture supplies the full admission oracle. This
	// pure-host test checks the Product mint boundary without spawning an agent.
	f := privateRefinementAuthorityFixture(t)
	thread, e := f.refinement.CreateThread(context.Background(), f.user, f.story.ID, CreateRefinementRequest{})
	if e != nil {
		t.Fatal(e)
	}
	cwd := thread.CWD
	if _, e = os.Stat(cwd); !os.IsNotExist(e) {
		t.Fatal("workroot no longer lazy", e)
	}
	if e = os.MkdirAll(cwd, 0777); e != nil {
		t.Fatal(e)
	}
	ctx, release, e := f.refinement.refinementTurnContext(context.Background(), thread)
	if e != nil {
		t.Fatal(e)
	}
	release()
	if ctx == nil {
		t.Fatal("generated root missing context")
	}
	// A linked thread copying the same existing CWD was not minted by fallback.
	cwdPointer := &cwd
	if _, e = f.repo.UpdateStory(context.Background(), f.story.ID, productrepo.StoryPatch{CWD: &cwdPointer}); e != nil {
		t.Fatal(e)
	}
	discovery, e := f.repo.CreateDiscoveryRun(context.Background(), productrepo.NewDiscoveryRun{StoryID: f.story.ID, WorkspaceID: f.story.WorkspaceID, SwarmID: "swarm", ProjectID: "project", BriefMD: "Source linked cwd", CreatedBy: f.user.ID})
	if e != nil {
		t.Fatal(e)
	}
	linked, e := f.refinement.CreateThread(context.Background(), f.user, f.story.ID, CreateRefinementRequest{DiscoveryRunID: &discovery.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = f.refinement.refinementTurnContext(context.Background(), linked); e == nil {
		t.Fatal("user-derived path minted authority")
	}
	linked.CWD = filepath.Dir(cwd)
	ctx, release, e = f.refinement.refinementTurnContext(context.Background(), linked)
	if e != nil {
		t.Fatal(e)
	}
	release()
	if ctx == nil {
		t.Fatal("ordinary cwd lost original context")
	}
}

type refinementAuthorityFixture struct {
	refinement *Refinement
	user       identity.User
	repo       *productrepo.Repository
	story      productrepo.ProductStory
}

func privateRefinementAuthorityFixture(t *testing.T) refinementAuthorityFixture {
	t.Helper()
	o, r, _, _, story := privateLauncher(t)
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	data := t.TempDir()
	manager := sessionmanager.New(sessionsrepo.New(o.Store), o.Events, registry, sessionmanager.Options{DataDir: data, Home: r.options.Home, Isolated: true})
	turns := agentrun.NewService(manager)
	t.Cleanup(func() { turns.Close(context.Background()); manager.ShutdownAll(context.Background()) })
	r.options.Host.options.Manager = manager
	r.options.Host.options.Turns = turns
	resolver, e := providerresolve.New(o.Store, registry)
	if e != nil {
		t.Fatal(e)
	}
	refine, e := NewRefinement(RefinementOptions{Runtime: r, Providers: resolver, Registry: registry, Swarm: swarmrepo.New(o.Store), DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	return refinementAuthorityFixture{refine, identity.User{ID: "owner"}, o.Repository, story}
}
