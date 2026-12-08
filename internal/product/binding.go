package product

import "otto/internal/productrepo"

// UsesRepository observes the actual borrowed authority without constructing a
// second repository or treating equal store configuration as pointer identity.
func (s *Service) UsesRepository(repo *productrepo.Repository) bool {
	return s != nil && s.repo != nil && s.repo == repo
}
