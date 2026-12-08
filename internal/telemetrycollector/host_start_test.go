package telemetrycollector

import (
	"context"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	usageSampler "otto/internal/usage/sampler"
	"testing"
)

func TestStartWithHostRequiresActualInspectorAndExplicitAbsence(t *testing.T) {
	s := coreService(t)
	if owner, err := StartWithHost(context.Background(), s.engine, t.TempDir(), telemetry.DefaultConfig(), HostResources{Headless: true}); err == nil || owner != nil {
		t.Fatal("missing inspector accepted", owner, err)
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	if owner, err := StartWithHost(context.Background(), s.engine, t.TempDir(), telemetry.DefaultConfig(), HostResources{Inspector: inspector}); err == nil || owner != nil {
		t.Fatal("missing positive UI receipt silently treated as measured", owner, err)
	}
}
func TestStartWithHostBorrowsOneConcreteInspectorAndEngine(t *testing.T) {
	s := coreService(t)
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := StartWithHost(context.Background(), s.engine, t.TempDir(), telemetry.DefaultConfig(), HostResources{Inspector: inspector, Headless: true})
	if err != nil {
		if owner != nil {
			owner.Close(context.Background())
		}
		t.Fatal(err)
	}
	defer owner.Close(context.Background())
	if owner.engine != s.engine || owner.managed.reader != inspector || owner.sampler.identity != inspector {
		t.Fatal("host dependencies replaced")
	}
	if _, ok := owner.sampler.raw.(*usageSampler.ProcessResources); !ok {
		t.Fatal("production host substituted fake resource reader")
	}
	if owner.Status().Enabled || owner.Status().CollectorReady {
		t.Fatal("headless disabled host pretended ready")
	}
	if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() {
		t.Fatal("host did not join", err)
	}
	if s.engine.ClickHouse() != nil {
		t.Fatal("disabled borrowed engine unexpectedly started")
	}
}
