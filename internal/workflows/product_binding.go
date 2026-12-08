package workflows

import (
	"otto/internal/product"
	"otto/internal/productrepo"
)

// UsesProduct observes the captured borrowed authority without exposing mutable
// host options or replacing any service, repository or selected state.
func (s *Service) UsesProduct(service *product.Service, repo *productrepo.Repository) bool {
	return s != nil && s.o.Store != nil && s.o.Store.db != nil && s.o.Product != nil &&
		service != nil && repo != nil && s.o.Product.Service == service && s.o.Product.Repository == repo &&
		service.UsesRepository(repo) && repo.UsesStore(s.o.Store.db)
}
