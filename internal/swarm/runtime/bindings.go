package runtime

import (
	"otto/internal/events"
	"otto/internal/productrepo"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

// Bindings observes the actual source host authorities. Callers borrow their
// lifetime; copying this record never transfers shutdown ownership or replaces
// Host state. This keeps HTTP and ingest composition on the same selected graph.
type Bindings struct {
	Store         *state.Store
	Repository    *swarmrepo.Repository
	Service       *swarm.Service
	Manager       *sessionmanager.Manager
	Events        *events.Bus
	Secrets       secrets.SecretStore
	Products      *productrepo.Repository
	Home, DataDir string
}

func (h *Host) Bindings() Bindings {
	if h == nil {
		return Bindings{}
	}
	o := h.options
	return Bindings{Store: o.Store, Repository: o.Repository, Service: o.Service, Manager: o.Manager, Events: o.Events, Secrets: o.Secrets, Products: o.Products, Home: o.Home, DataDir: o.DataDir}
}
