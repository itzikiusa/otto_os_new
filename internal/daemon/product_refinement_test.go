package daemon

import (
	"context"
	"os"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/swarmrepo"
	"path/filepath"
	"strings"
	"testing"
)

func TestProductRefinementSourceCRUDLazinessAndClosedActualTurnsKeepUserMessage(t *testing.T) {
	f, o := privateProductHost(t)
	o.DataDir = filepath.Join(t.TempDir(), "uncreated-root")
	o.Swarm = swarmrepo.New(f.store)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	if owner.refinement == nil {
		t.Fatal("actual refinement owner missing")
	}
	ref := owner.refinement
	ctx := context.Background()
	s, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Refine source", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	th, e := ref.CreateThread(ctx, f.owner, s.ID, product.CreateRefinementRequest{Title: ptrForProduct("  Specific title  "), DiscoveryRunID: ptrForProduct(" \t ")})
	if e != nil {
		t.Fatal(e)
	}
	if th.Title != "  Specific title  " || th.DiscoveryRunID != nil || !strings.HasPrefix(th.CWD, o.DataDir+"/product/refine/") || filepath.Base(th.CWD) == th.ID {
		t.Fatal(th)
	}
	if _, e = os.Stat(o.DataDir); !os.IsNotExist(e) {
		t.Fatal("constructor/create eagerly allocated cwd", e)
	}
	list, e := ref.ListThreads(ctx, f.owner, s.ID)
	if e != nil || len(list) != 1 {
		t.Fatal(list, e)
	}
	detail, e := ref.GetThread(ctx, f.owner, th.ID)
	if e != nil || detail.Messages == nil || len(detail.Messages) != 0 {
		t.Fatal(detail, e)
	}
	archived, e := ref.ArchiveThread(ctx, f.owner, th.ID)
	if e != nil || archived.Status != "archived" {
		t.Fatal(archived, e)
	}
	if stopped, e := ref.StopTurn(ctx, f.owner, th.ID, "unknown"); e != nil || stopped {
		t.Fatal(stopped, e)
	}
	if e = o.Turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	_, e = ref.SendMessage(ctx, f.owner, th.ID, product.SendRefinementRequest{Body: "Preserve user words on failed real turn", TurnID: ptrForProduct("closed-source")})
	if e == nil {
		t.Fatal("closed real Turns accepted")
	}
	detail, e = ref.GetThread(ctx, f.owner, th.ID)
	if e != nil || len(detail.Messages) != 1 || detail.Messages[0].Role != "user" || detail.Messages[0].Body != "Preserve user words on failed real turn" {
		t.Fatal(detail, e)
	}
	if _, e = os.Stat(th.CWD); e != nil {
		t.Fatal("source cwd preparation omitted", e)
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("closed Turns invoked provider")
	}
}
func ptrForProduct(s string) *string { return &s }
