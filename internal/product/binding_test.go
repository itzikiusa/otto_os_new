package product

import (
	"otto/internal/productrepo"
	"testing"
)

func TestServiceUsesExactRepositoryAuthority(t *testing.T) {
	var none *Service
	if none.UsesRepository(nil) {
		t.Fatal("nil service has no repository")
	}
	_, r := runtimeFixture(t)
	repo := r.options.Service.repo
	if !r.options.Service.UsesRepository(repo) || r.options.Service.UsesRepository(nil) {
		t.Fatal("selected repository not retained")
	}
	if r.options.Service.UsesRepository(productrepo.New(r.options.Host.options.Store)) {
		t.Fatal("same-store distinct repository confused with actual borrowed pointer")
	}
}
