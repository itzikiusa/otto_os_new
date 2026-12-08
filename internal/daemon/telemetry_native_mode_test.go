package daemon

import (
	"context"
	"otto/internal/auth"
	"otto/internal/processidentity"
	"otto/internal/telemetrycollector"
	"testing"
)

func TestTelemetryHostNativePendingIsExplicitNotHeadless(t *testing.T) {
	f := integrated(t, nil)
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	home, _ := f.options.Home()
	owner, e := composeTelemetry(context.Background(), f.store, auth.WithCache(f.store, f.app.cache), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.usage, f.app.sessions, f.app.eventBus, telemetryHostOptions{Inspector: inspector, Mode: telemetrycollector.HostModeNativePending, Home: home})
	if owner != nil {
		defer owner.Close(context.Background())
	}
	if e != nil || owner == nil {
		t.Fatal("explicit native pending rejected", e)
	}
	if owner.service.Status().CollectorReady {
		t.Fatal("pending native host manufactured readiness")
	}
}
