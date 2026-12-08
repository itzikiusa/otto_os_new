package main

import (
	"context"
	"errors"
	"testing"
)

func TestInstalledLaunchFixtureSupervisorLabelAndNoLaunchctl(t *testing.T) {
	f := launchFixture(t)

	for _, bad := range []string{"com.otto.rewrite.daemon", "com.evil.daemon", "com.otto.fixture.", "com.otto.fixture..escape", "com.otto.fixture...escape", "com.otto.fixture./bad", "com.otto.fixture.bad\\slash"} {
		in := f.input
		in.FixtureLabel = bad
		if _, err := prepareInstalledLaunch(context.Background(), in); err == nil {
			t.Fatalf("accepted invalid fixture launchd label %q", bad)
		}
	}

	defaultPlan, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatalf("default installed launch plan failed: %v", err)
	}
	if defaultPlan.HostOptions.Commands != nil {
		t.Fatal("expected nil HostOptions.Commands when NoLaunchctl=false")
	}

	in := f.input
	in.FixtureLabel = "com.otto.fixture.unit-test"
	in.NoLaunchctl = true
	plan, err := prepareInstalledLaunch(context.Background(), in)
	if err != nil {
		t.Fatalf("valid fixture supervisor options rejected: %v", err)
	}
	if plan.HostOptions.Label != "com.otto.fixture.unit-test" {
		t.Fatalf("expected fixture label, got %q", plan.HostOptions.Label)
	}
	if plan.HostOptions.Commands == nil {
		t.Fatal("expected HostOptions.Commands refusal runner when NoLaunchctl=true")
	}
	if _, err := plan.HostOptions.Commands.Run(context.Background(), "bootstrap", "gui/501", "/tmp/x.plist"); err == nil {
		t.Fatal("NoLaunchctl Commands runner must refuse launchctl execution")
	} else if !errors.Is(err, context.Canceled) {
		t.Fatalf("NoLaunchctl Commands error must wrap context.Canceled to bypass bootstrap retry loop, got: %v", err)
	}
}
