package product

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/canvas"
	"otto/internal/productrepo"
)

func TestDiscoveryGeneratedAuthorityMintsOnlySameCapturedFallback(t *testing.T) {
	f := privateRefinementAuthorityFixture(t)
	ctx := context.Background()
	var noCWD *string
	if _, e := f.repo.UpdateStory(ctx, f.story.ID, productrepo.StoryPatch{CWD: &noCWD}); e != nil {
		t.Fatal(e)
	}
	d, e := NewDiscoveryChat(DiscoveryChatOptions{Runtime: f.refinement.options.Runtime, Providers: f.refinement.options.Providers, Registry: f.refinement.options.Registry, Canvas: canvas.NewRepo(f.refinement.options.Runtime.options.Host.options.Store), DataDir: f.refinement.options.DataDir})
	if e != nil {
		t.Fatal(e)
	}
	chat, e := d.CreateChat(ctx, f.user, f.story.ID, CreateDiscoveryChatRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(chat.CWD); !os.IsNotExist(e) {
		t.Fatal("mint eagerly allocated fallback workroot", e)
	}
	receipt := filepath.Join(d.options.DataDir, "product", "discovery-authority", chat.ID+".json")
	if st, e := os.Stat(receipt); e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("host fallback receipt missing/private", st, e)
	}
	if owned, e := d.prepareDiscoveryRoot(ctx, chat); e != nil || !owned {
		t.Fatal(owned, e)
	}
	granted, release, e := d.discoveryTurnContext(ctx, chat)
	if e != nil || granted == nil {
		t.Fatal(e)
	}
	release()
	release()
	cwd := chat.CWD
	if _, e = f.repo.UpdateStory(ctx, f.story.ID, productrepo.StoryPatch{CWD: ptr(&cwd)}); e != nil {
		t.Fatal(e)
	}
	linked, e := d.CreateChat(ctx, f.user, f.story.ID, CreateDiscoveryChatRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if linked.CWD != chat.CWD {
		t.Fatal(linked)
	}
	if _, e = d.prepareDiscoveryRoot(ctx, linked); e == nil {
		t.Fatal("linked path adopted another chat's host provenance")
	}
	if _, _, e = d.discoveryTurnContext(ctx, linked); e == nil {
		t.Fatal("linked path minted a grant")
	}
}
func TestDiscoveryMismatchedDataRootKeepsOrdinarySourcePathWithoutReceipt(t *testing.T) {
	f := privateRefinementAuthorityFixture(t)
	ctx := context.Background()
	var noCWD *string
	if _, e := f.repo.UpdateStory(ctx, f.story.ID, productrepo.StoryPatch{CWD: &noCWD}); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(t.TempDir(), "ordinary-uncreated")
	d, e := NewDiscoveryChat(DiscoveryChatOptions{Runtime: f.refinement.options.Runtime, Providers: f.refinement.options.Providers, Registry: f.refinement.options.Registry, Canvas: canvas.NewRepo(f.refinement.options.Runtime.options.Host.options.Store), DataDir: root})
	if e != nil {
		t.Fatal(e)
	}
	chat, e := d.CreateChat(ctx, f.user, f.story.ID, CreateDiscoveryChatRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if owned, e := d.prepareDiscoveryRoot(ctx, chat); e != nil || owned {
		t.Fatal(owned, e)
	}
	granted, release, e := d.discoveryTurnContext(ctx, chat)
	if e != nil || granted != ctx {
		t.Fatal(e)
	}
	release()
	if _, e = os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("ordinary root no longer lazy", e)
	}
}
