package product

import (
	"context"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/productrepo"
	"path/filepath"
	"testing"
)

func TestMockupScratchGenerationIsActualAttachmentOwnedAndCleanupAllowsSourceRetry(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, _, _, _, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(m.options.Media.options.DataDir, "product/mockup_assist", a.ID)
	prepared, e := m.prepareMockupScratch(ctx, a, dir)
	if e != nil || !prepared {
		t.Fatal(prepared, e)
	}
	grant, revoke, e := m.mockupTurnContext(ctx, a, dir)
	if e != nil {
		t.Fatal(e)
	}
	_, e = m.finishMockup(grant, a, false, dir, agentrun.AssistOutcome[productrepo.ProductAttachment]{Kind: agentrun.AssistStopped})
	if e == nil {
		t.Fatal("source stop error missing")
	}
	revoke()
	if prepared, e = m.prepareMockupScratch(ctx, a, dir); e != nil || !prepared {
		t.Fatal("source existing-attachment retry", prepared, e)
	}
	grant, revoke, e = m.mockupTurnContext(ctx, a, dir)
	if e != nil {
		t.Fatal(e)
	}
	revoke()
	if grant == nil {
		t.Fatal("grant")
	}
}
func TestMockupScratchManualPathAndForeignBindingNeverMintAuthority(t *testing.T) {
	m, f := mockupFixture(t)
	ctx := context.Background()
	a, _, _, _, _, e := m.resolveTarget(ctx, f.story, f.user.ID, MockupAssistRequest{})
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(m.options.Media.options.DataDir, "product/mockup_assist", a.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = m.prepareMockupScratch(ctx, a, dir); e == nil {
		t.Fatal("manual path adopted")
	}
	if _, _, e = m.mockupTurnContext(ctx, a, dir); e == nil {
		t.Fatal("unminted manual path granted")
	}
	a.ID = core.NewID()
	if _, e = m.prepareMockupScratch(ctx, a, dir); e == nil {
		t.Fatal("different attachment path granted")
	}
}
