package product

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
)

func TestRefinementOwnedFallbackDoesNotPrepareEscapingSymlinkParent(t *testing.T) {
	f := privateRefinementAuthorityFixture(t)
	ctx := context.Background()
	thread, e := f.refinement.CreateThread(ctx, f.user, f.story.ID, CreateRefinementRequest{})
	if e != nil {
		t.Fatal(e)
	}
	// Closed actual Turns makes this an admission/filesystem fixture only.
	if e = f.refinement.options.Runtime.options.Host.options.Turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	outside := t.TempDir()
	if e = os.Symlink(outside, filepath.Dir(thread.CWD)); e != nil {
		t.Fatal(e)
	}
	if _, e = f.refinement.SendMessage(ctx, f.user, thread.ID, SendRefinementRequest{Body: "No escaped preparation"}); e == nil {
		t.Fatal("unsafe owned workroot accepted")
	}
	if _, e = os.Stat(filepath.Join(outside, filepath.Base(thread.CWD))); !os.IsNotExist(e) {
		t.Fatal("owned fallback created a directory outside captured root before validating authority", e)
	}
}

func TestRefinementOwnedFallbackPreparationCreatesOnlyMintedRootAndRetainsInode(t *testing.T) {
	f := privateRefinementAuthorityFixture(t)
	ctx := context.Background()
	thread, e := f.refinement.CreateThread(ctx, f.user, f.story.ID, CreateRefinementRequest{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(thread.CWD); !os.IsNotExist(e) {
		t.Fatal("root allocated before preparation", e)
	}
	owned, e := f.refinement.prepareRefinementRoot(ctx, thread)
	if e != nil || !owned {
		t.Fatal(owned, e)
	}
	granted, release, e := f.refinement.refinementTurnContext(ctx, thread)
	if e != nil || granted == nil {
		t.Fatal(e)
	}
	release()
	if e = os.Rename(thread.CWD, thread.CWD+"-old"); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(thread.CWD, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = f.refinement.prepareRefinementRoot(ctx, thread); e == nil {
		t.Fatal("preparation rebound replaced inode")
	}
	copied := thread
	copied.ID = "00000000000000000000000001"
	copied.CWD = filepath.Join(filepath.Dir(thread.CWD), core.NewID())
	if _, e = f.refinement.prepareRefinementRoot(ctx, copied); e == nil {
		t.Fatal("unminted root prepared")
	}
	if _, e = os.Stat(copied.CWD); !os.IsNotExist(e) {
		t.Fatal("unminted root allocated", e)
	}
}
