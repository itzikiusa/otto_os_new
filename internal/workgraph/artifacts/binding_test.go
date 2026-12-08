package artifacts

import (
	"otto/internal/workgraph"
	"testing"
)

func TestAvailableForChecksActualServiceAndOwnedLifetime(t *testing.T) {
	mirror, store, service, _, _ := fixture(t)
	if !mirror.AvailableFor(service) || mirror.AvailableFor(nil) || mirror.AvailableFor(workgraph.New(workgraph.NewRepo(store), nil)) || (&Mirror{}).AvailableFor(service) || (*Mirror)(nil).AvailableFor(service) {
		t.Fatal("actual mirror binding")
	}
	mirror.Close()
	if mirror.AvailableFor(service) {
		t.Fatal("closed borrowed mirror still available")
	}
}
