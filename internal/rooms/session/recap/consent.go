// Package recap contains ordinary session-room capture and archive primitives.
// Consent is serialized by its owning room; it never starts capture implicitly.
package recap

import (
	"maps"
	"otto/internal/core"
)

type State string

const (
	AwaitingConsent State = "awaiting_consent"
	Ready           State = "ready"
	Capturing       State = "capturing"
	Finalizing      State = "finalizing"
	Paused          State = "paused"
	Stopped         State = "stopped"
)

type consent struct {
	epoch               uint64
	state               State
	consented, required map[string]struct{}
}

func newConsent(required []string) *consent {
	return &consent{epoch: 1, state: AwaitingConsent, consented: map[string]struct{}{}, required: memberSet(required)}
}

func memberSet(ids []string) map[string]struct{} {
	set := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set
}

func (c *consent) consent(id string, epoch uint64, allow bool) error {
	_, required := c.required[id]
	if epoch != c.epoch || c.state == Stopped || !required {
		return core.Error{Kind: core.Forbidden, Detail: "Capture consent epoch expired"}
	}
	if !allow {
		ids := make([]string, 0, len(c.required))
		for id := range c.required {
			ids = append(ids, id)
		}
		c.interrupt(ids, false)
		return nil
	}
	c.consented[id] = struct{}{}
	if c.state != Capturing && c.state != Finalizing {
		c.state = AwaitingConsent
		if maps.Equal(c.consented, c.required) {
			c.state = Ready
		}
	}
	return nil
}

func (c *consent) start(epoch uint64) error {
	if epoch != c.epoch || c.state != Ready || len(c.required) == 0 || !maps.Equal(c.consented, c.required) {
		return core.Error{Kind: core.Forbidden, Detail: "Every connected participant must opt in before the host starts capture"}
	}
	c.state = Capturing
	return nil
}

func (c *consent) interrupt(required []string, stop bool) {
	if c.state == Stopped {
		return
	}
	c.epoch++
	c.required = memberSet(required)
	c.consented = map[string]struct{}{}
	c.state = Paused
	if stop {
		c.state = Stopped
	}
}

func (c *consent) accepts(epoch uint64) bool { return c.state == Capturing && c.epoch == epoch }
