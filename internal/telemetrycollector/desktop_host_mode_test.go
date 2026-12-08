package telemetrycollector

import (
	"context"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	usageSampler "otto/internal/usage/sampler"
	"testing"
)

type modeRawFixture struct{ cohortReads int }

func (r *modeRawFixture) ResourceCoalition(context.Context, processidentity.Basic) (uint64, bool, error) {
	r.cohortReads++
	return 7, true, nil
}
func (r *modeRawFixture) Snapshot(context.Context, processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error) {
	return usageSampler.ProcessResourceSnapshot{}, false, nil
}
func (r *modeRawFixture) LoadAverage(context.Context) (float64, error) { return 0, nil }
func TestDesktopHostModeHeadlessRejectsBeforeRawAndNativePendingUsesSameInspector(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	// Trusted-Go fixture issuance proves only same-process identity/mode policy;
	// no real AppKit/native attachment or resource observation is claimed.
	receipt, e := hostreceipt.NewIssuer(ctx).Issue(ctx, inspector, hostreceipt.Development, hostreceipt.NativeFacts{})
	if e != nil {
		t.Fatal(e)
	}
	s := coreService(t)
	raw := &modeRawFixture{}
	s.sampler = newResourceSampler(raw)
	s.sampler.identity = inspector
	s.hostMode = HostModeHeadless
	if owner, e := s.RegisterDesktopHost(ctx, receipt); e == nil || owner != nil {
		t.Fatal("headless registration admitted", e)
	}
	if raw.cohortReads != 0 || s.desktop != nil {
		t.Fatal("headless mode reached raw I/O", raw.cohortReads)
	}
	s.hostMode = HostModeNativePending
	other, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	s.sampler.identity = other
	if owner, e := s.RegisterDesktopHost(ctx, receipt); e == nil || owner != nil {
		t.Fatal("foreign inspector admitted", e)
	}
	if raw.cohortReads != 0 {
		t.Fatal("foreign inspector reached raw I/O")
	}
	s.sampler.identity = inspector
	owner, e := s.RegisterDesktopHost(ctx, receipt)
	if e != nil || owner == nil {
		t.Fatal("native pending receipt rejected", e)
	}
	if raw.cohortReads != 1 {
		t.Fatal("expected exact owned raw cohort check", raw.cohortReads)
	}
	if e = owner.Close(ctx); e != nil || !owner.ShutdownComplete() {
		t.Fatal(e)
	}
}

func TestDesktopHostModeConstructorsRetainExplicitMode(t *testing.T) {
	s := coreService(t)
	inspector, e := processidentity.NewInspector()
	if e != nil {
		t.Fatal(e)
	}
	for _, mode := range []HostMode{HostModeHeadless, HostModeNativePending} {
		owner, e := StartWithHost(context.Background(), s.engine, t.TempDir(), telemetry.DefaultConfig(), HostResources{Inspector: inspector, Mode: mode})
		if owner != nil {
			defer owner.Close(context.Background())
		}
		if e != nil || owner == nil {
			t.Fatal(e)
		}
		if owner.hostMode != mode {
			t.Fatal("constructor lost trusted hostmode", owner.hostMode, mode)
		}
	}
	owner, e := Start(context.Background(), s.engine, t.TempDir(), telemetry.DefaultConfig())
	if owner != nil {
		defer owner.Close(context.Background())
	}
	if e != nil || owner == nil || owner.hostMode != HostModeHeadless {
		t.Fatal("legacy Start lost source absence", e)
	}
}
