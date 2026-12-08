package designassist

import "otto/internal/designhall"

// UsesDesign observes the exact borrowed authority; it performs no IO and does
// not admit a job. A closed runtime retains the identity it was constructed with.
func (r *Runtime) UsesDesign(s *designhall.Service) bool {
	return r != nil && s != nil && r.o.Design == s && r.o.Store != nil && s.Store() != nil && s.Store().Pool() == r.o.Store && s.Bus() == r.o.Events
}
