package daemon

import (
	"context"
	"testing"
)

func TestIntegratedProductMountedWorkflowBorrowsActualService(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	d := productMountedDraft(t, f, token, ws)
	if f.app.product == nil || f.app.product.repo == nil || f.app.product.service == nil {
		t.Fatal("actual Product owner missing")
	}
	if !f.app.product.repo.UsesStore(f.store) || !f.app.product.service.UsesRepository(f.app.product.repo) {
		t.Fatal("Product owner replaced selected repository/store")
	}
	if f.app.workflows == nil || f.app.workflows.service == nil || !f.app.workflows.service.UsesProduct(f.app.product.service, f.app.product.repo) {
		t.Fatal("Workflow must borrow exact mounted Product service+repository")
	}
	row, e := f.app.product.repo.GetStory(context.Background(), d.Story.ID)
	if e != nil || row.Title != d.Story.Title {
		t.Fatal("HTTP did not use actual borrowed Product repository", row, e)
	}
}
