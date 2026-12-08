package sessionshttp

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestIndependentSessionAuxRejectsForeignNetworkStore(t *testing.T) {
	f := setup(t)
	foreign, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "foreign.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	options := f.handler.(*handler).o
	options.NetworkStore = foreign
	if _, e = New(options); e == nil {
		t.Fatal("sessions and network profile repositories accepted from different Stores")
	}
}
