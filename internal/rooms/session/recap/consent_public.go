package recap

import "sort"

// Consent is serialized by its owning Room, just like the source state machine.
// Its public projection owns all mutable slices and never starts capture.
type Consent struct{ inner *consent }

func NewConsent(required []string) *Consent { return &Consent{inner: newConsent(required)} }
func (c *Consent) Consent(id string, epoch uint64, allow bool) error {
	return c.inner.consent(id, epoch, allow)
}
func (c *Consent) Start(epoch uint64) error               { return c.inner.start(epoch) }
func (c *Consent) Interrupt(required []string, stop bool) { c.inner.interrupt(required, stop) }
func (c *Consent) Accepts(epoch uint64) bool              { return c.inner.accepts(epoch) }
func (c *Consent) Processing(epoch uint64) bool {
	return c.inner.epoch == epoch && (c.inner.state == Capturing || c.inner.state == Finalizing)
}
func (c *Consent) Finalize() { c.inner.state = Finalizing }
func (c *Consent) View() Capture {
	ids := make([]string, 0, len(c.inner.consented))
	for id := range c.inner.consented {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return Capture{State: c.inner.state, Epoch: c.inner.epoch, ConsentedMemberIDs: ids}
}
