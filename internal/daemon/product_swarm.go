package daemon

import (
	"errors"
	"otto/internal/producthttp"
	"otto/internal/productswarm"
)

// bindProductSwarm is constructor-only composition after the actual Swarm host
// exists. Both features continue borrowing the same Product admission/lifetime.
// Any start, HTTP admission, closure or second binding permanently refuses it.
func bindProductSwarm(owner *productRuntime, swarm *swarmRuntime) error {
	if owner == nil || swarm == nil {
		return errors.New("Product Swarm binding requires actual owners")
	}
	swarm.mu.Lock()
	defer swarm.mu.Unlock()
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if swarm.closed || swarm.started || swarm.ctx == nil || swarm.ctx.Err() != nil || owner.closed || owner.ctx == nil || owner.ctx.Err() != nil || owner.httpAdmitted || owner.swarmDiscovery != nil {
		return errors.New("Product Swarm binding is only permitted once before start or HTTP admission")
	}
	bindings := swarm.host.Bindings()
	if bindings.Products != owner.repo || !owner.repo.UsesStore(bindings.Store) || owner.bus != bindings.Events || owner.manager != bindings.Manager {
		return errors.New("Product Swarm binding requires actual same Product/Swarm authorities")
	}
	bridge, e := productswarm.New(swarm.host, owner.service)
	if e != nil {
		return e
	}
	handler, e := producthttp.NewSwarmDiscovery(owner.leaf, bridge)
	if e != nil {
		return e
	}
	owner.swarmDiscovery = handler
	return nil
}
