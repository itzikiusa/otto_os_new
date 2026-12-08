package projector

import (
	"otto/internal/workgraph"
	"testing"
)

func TestActiveForChecksActualServiceAndOwnedLifetime(t *testing.T) {
	p, store, _, _ := fixture(t)
	if !p.ActiveFor(p.service) || p.ActiveFor(nil) || p.ActiveFor(workgraph.New(workgraph.NewRepo(store), p.events)) || (&SessionProjector{}).ActiveFor(p.service) || (*SessionProjector)(nil).ActiveFor(p.service) {
		t.Fatal("actual session projector binding")
	}
	p.Close()
	if p.ActiveFor(p.service) {
		t.Fatal("stopped subscriber still active")
	}
}
