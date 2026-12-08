package product

import (
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"testing"
	"time"
)

func TestSourceMediaBaseUpdatedAtGuard(t *testing.T) {
	now, e := chronotime.FromTime(time.Date(2026, 9, 5, 12, 0, 0, 0, time.UTC))
	if e != nil {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(nil, now); e != nil {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(ptr("  "), now); e != nil {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(ptr("2026-09-05T12:00:00Z"), now); e != nil {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(ptr("2026-09-05T14:00:00+02:00"), now); e != nil {
		t.Fatal(e)
	}
	e = CheckAttachmentBaseUpdatedAt(ptr("2026-09-05T11:59:59Z"), now)
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict {
		t.Fatal(e)
	}
	e = CheckAttachmentBaseUpdatedAt(ptr("yesterday"), now)
	if !errors.As(e, &ce) || ce.Kind != core.Invalid {
		t.Fatal(e)
	}
}
func TestMediaTimestampGuardUsesStrictSourceDiagnosticsAndUTCConflictIdentity(t *testing.T) {
	now, e := chronotime.FromTime(time.Date(2026, 9, 5, 12, 0, 0, 0, time.UTC))
	if e != nil {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(ptr("yesterday"), now); e == nil || e.Error() != "invalid: base_updated_at is not RFC 3339: premature end of input" {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(ptr("2026-09-05T13:59:59+02:00"), now); e == nil || e.Error() != "conflict: attachment changed since 2026-09-05T11:59:59+00:00 (now 2026-09-05T12:00:00+00:00); reload before saving" {
		t.Fatal(e)
	}
	if e = CheckAttachmentBaseUpdatedAt(ptr("2026-9-5T12:00:00Z"), now); e == nil {
		t.Fatal("relaxed datetime substituted for strict API")
	}
}
