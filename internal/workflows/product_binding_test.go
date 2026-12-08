package workflows

import (
	"otto/internal/product"
	"otto/internal/productrepo"
	"testing"
)

func TestWorkflowUsesActualSelectedProductAuthority(t *testing.T) {
	f := workflowActualPublicationFixture(t, "jira")
	service, repo := f.host.Service, f.host.Repository
	if !f.s.UsesProduct(service, repo) {
		t.Fatal("actual borrowed Product identity not recognized")
	}
	var absent *Service
	for _, s := range []*Service{nil, absent, new(Service)} {
		if s.UsesProduct(service, repo) {
			t.Fatal("absent Workflow authority matched")
		}
	}
	if f.s.UsesProduct(nil, repo) || f.s.UsesProduct(service, nil) || f.s.UsesProduct(new(product.Service), repo) || f.s.UsesProduct(service, productrepo.New(f.store.db)) || f.s.UsesProduct(service, productrepo.New(nil)) {
		t.Fatal("foreign/uninitialized Product authority matched")
	}
}
