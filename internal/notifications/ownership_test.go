package notifications

import (
	"otto/internal/events"
	"testing"
)

func TestUsesStoreSelectedForeignNilAndUninitialized(t *testing.T) {
	repo, store := fixture(t)
	_, foreign := fixture(t)
	bus, e := events.NewBus(2)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	service, e := NewService(repo, bus)
	if e != nil {
		t.Fatal(e)
	}
	if !repo.UsesStore(store) || repo.UsesStore(foreign) || repo.UsesStore(nil) || (&Repo{}).UsesStore(store) || (*Repo)(nil).UsesStore(store) {
		t.Fatal("repository ownership mismatch")
	}
	if !service.UsesStore(store) || service.UsesStore(foreign) || service.UsesStore(nil) || (&Service{}).UsesStore(store) || (*Service)(nil).UsesStore(store) {
		t.Fatal("service ownership mismatch")
	}
}
