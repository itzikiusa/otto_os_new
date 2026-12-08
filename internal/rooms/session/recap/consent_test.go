package recap

import (
	"reflect"
	"testing"
)

// Source recap/consent.rs: capture_needs_every_current_member_and_explicit_start.
func TestCaptureNeedsEveryCurrentMemberAndExplicitStart(t *testing.T) {
	c := newConsent([]string{"host", "guest"})
	if c.start(1) == nil {
		t.Fatal("capture started without consent")
	}
	if err := c.consent("host", 1, true); err != nil {
		t.Fatal(err)
	}
	if c.accepts(1) {
		t.Fatal("partial consent started capture")
	}
	if err := c.consent("guest", 1, true); err != nil {
		t.Fatal(err)
	}
	if c.state != Ready || c.accepts(1) {
		t.Fatal("unanimous consent must only ready capture")
	}
	if err := c.start(1); err != nil {
		t.Fatal(err)
	}
	if !c.accepts(1) {
		t.Fatal("explicit start did not activate epoch")
	}
}

// Source recap/consent.rs: withdrawal_and_new_member_fence_old_uploads_and_never_auto_resume.
func TestWithdrawalAndNewMemberFenceOldUploadsAndNeverAutoResume(t *testing.T) {
	c := newConsent([]string{"host"})
	if err := c.consent("host", 1, true); err != nil {
		t.Fatal(err)
	}
	if err := c.start(1); err != nil {
		t.Fatal(err)
	}
	c.interrupt([]string{"host", "guest"}, false)
	if c.accepts(1) || c.epoch != 2 || len(c.consented) != 0 {
		t.Fatal("membership did not fence old epoch")
	}
	if c.consent("guest", 1, true) == nil {
		t.Fatal("stale consent accepted")
	}
	for _, id := range []string{"host", "guest"} {
		if err := c.consent(id, 2, true); err != nil {
			t.Fatal(err)
		}
	}
	if c.accepts(2) {
		t.Fatal("capture resumed automatically")
	}
	if err := c.start(2); err != nil {
		t.Fatal(err)
	}
	if err := c.consent("guest", 2, false); err != nil {
		t.Fatal(err)
	}
	if c.epoch != 3 || c.accepts(2) || c.state != Paused {
		t.Fatal("withdrawal did not fence capture")
	}
}

// Source recap/consent.rs: stopped_recaps_cannot_restart.
func TestStoppedRecapsCannotRestart(t *testing.T) {
	c := newConsent([]string{"host"})
	c.interrupt([]string{"host"}, true)
	if c.consent("host", 2, true) == nil || c.start(2) == nil {
		t.Fatal("stopped recap restarted")
	}
	c.interrupt([]string{"replacement"}, false)
	if c.epoch != 2 || c.state != Stopped || !reflect.DeepEqual(c.required, map[string]struct{}{"host": {}}) {
		t.Fatal("stopped recap was mutated")
	}
}

func TestConsentCopiesRequiredAndRejectsUnknownIdentityAndEmptyStart(t *testing.T) {
	ids := []string{"host", "host"}
	c := newConsent(ids)
	ids[0] = "attacker"
	if len(c.required) != 1 {
		t.Fatal("required IDs are a set")
	}
	if err := c.consent("attacker", 1, true); err == nil || err.Error() != "forbidden: Capture consent epoch expired" {
		t.Fatalf("wrong unknown-identity result: %v", err)
	}
	if err := c.consent("host", 1, true); err != nil {
		t.Fatal(err)
	}
	c.state = Finalizing
	if err := c.consent("host", 1, true); err != nil || c.state != Finalizing {
		t.Fatal("consent changed finalizing state")
	}
	empty := newConsent(nil)
	if err := empty.start(1); err == nil || err.Error() != "forbidden: Every connected participant must opt in before the host starts capture" {
		t.Fatalf("wrong empty-start result: %v", err)
	}
}

func TestStartRequiresIdenticalConsentSetNotOnlyCardinality(t *testing.T) {
	c := newConsent([]string{"host"})
	c.state = Ready
	c.consented = map[string]struct{}{"another-member": {}}
	if c.start(1) == nil {
		t.Fatal("source compares member sets, not only their lengths")
	}
}
