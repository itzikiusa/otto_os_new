package githttp

import (
	"errors"

	"otto/internal/proof"
	"otto/internal/state"
)

// BindProofHost borrows the concrete service and checks the composition's store
// identity. Returning the same pointer lets workflow bindings reuse Git's real
// proof gate. This creates no independent cache, service or background lifetime.
func BindProofHost(store *state.Store, service *proof.Service) (ProofHost, error) {
	if store == nil || service == nil || !service.UsesStore(store) {
		return nil, errors.New("Git proof host requires the same actual state store")
	}
	return service, nil
}
