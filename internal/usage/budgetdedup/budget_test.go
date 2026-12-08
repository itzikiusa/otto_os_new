package budgetdedup

import (
	"testing"
	"time"
)

func TestSourceCheckSkipsUntilUsageConfigOrDayChanges(t *testing.T) {
	t0 := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	d := New()
	first := At(3, "{cap:10}", t0)
	if d.UnchangedSinceLastCheck(first) {
		t.Fatal("first check must run")
	}
	d.MarkChecked(first)
	if !d.UnchangedSinceLastCheck(At(3, "{cap:10}", t0.Add(time.Minute))) {
		t.Fatal("idle tick must skip")
	}
	for _, stamp := range []Stamp{At(4, "{cap:10}", t0), At(3, "{cap:5}", t0), At(3, "{cap:10}", t0.Add(24*time.Hour))} {
		if d.UnchangedSinceLastCheck(stamp) {
			t.Fatal("changed stamp skipped", stamp)
		}
	}
	d.Clear()
	if d.UnchangedSinceLastCheck(first) {
		t.Fatal("reenable must check")
	}
}

func TestSourceFirstCrossingEmitsExceededOnce(t *testing.T) {
	d := New()
	if d.Apply("provider", "claude", true) != Exceeded {
		t.Fatal("first crossing")
	}
	for range 2 {
		if d.Apply("provider", "claude", true) != NoChange {
			t.Fatal("repeated exceeded")
		}
	}
	if !d.IsAlerted("provider", "claude") {
		t.Fatal("missing alert")
	}
}

func TestSourceRecoveryEmitsOnceThenStops(t *testing.T) {
	d := New()
	if d.Apply("workspace", "ws1", true) != Exceeded || d.Apply("workspace", "ws1", false) != Recovered || d.Apply("workspace", "ws1", false) != NoChange || d.IsAlerted("workspace", "ws1") {
		t.Fatal("recovery lifecycle")
	}
}

func TestSourceRecrossingEmitsAgain(t *testing.T) {
	d := New()
	d.Apply("provider", "codex", true)
	d.Apply("provider", "codex", false)
	if d.Apply("provider", "codex", true) != Exceeded {
		t.Fatal("recrossing")
	}
}

func TestSourceIndependentKeys(t *testing.T) {
	d := New()
	for _, pair := range [][2]string{{"provider", "claude"}, {"provider", "codex"}, {"workspace", "ws1"}} {
		if d.Apply(pair[0], pair[1], true) != Exceeded {
			t.Fatal(pair)
		}
	}
	if d.Apply("provider", "claude", true) != NoChange {
		t.Fatal("independent existing key")
	}
}

func TestSourceNoCrossingNeverEmits(t *testing.T) {
	d := New()
	for range 5 {
		if d.Apply("provider", "claude", false) != NoChange {
			t.Fatal("below cap")
		}
	}
}

func TestSourceClearResetsAllAlerts(t *testing.T) {
	d := New()
	d.Apply("provider", "claude", true)
	d.Apply("workspace", "ws1", true)
	d.Clear()
	if d.IsAlerted("provider", "claude") || d.IsAlerted("workspace", "ws1") || d.Apply("provider", "claude", true) != Exceeded {
		t.Fatal("clear")
	}
}

func TestSourceStringNamespaceCollisionAndZeroValue(t *testing.T) {
	var d BudgetDedup
	if d.Apply("a:b", "c", true) != Exceeded || d.Apply("a", "b:c", true) != NoChange || d.Apply("a", "b:c", false) != Recovered {
		t.Fatal("source colon-composed keys changed")
	}
}

func TestBothUTCLocalDatesAndPrecheckSnapshotMatter(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("fixture", 2*60*60)
	defer func() { time.Local = old }()
	t0 := time.Date(2026, 10, 2, 21, 59, 0, 0, time.UTC)
	d := New()
	snapshot := At(7, "{}", t0)
	d.MarkChecked(snapshot)
	if d.UnchangedSinceLastCheck(At(7, "{}", t0.Add(2*time.Minute))) {
		t.Fatal("local day rolled without UTC roll")
	}
	t1 := time.Date(2026, 10, 2, 23, 59, 0, 0, time.UTC)
	d.MarkChecked(At(7, "{}", t1))
	if d.UnchangedSinceLastCheck(At(7, "{}", t1.Add(2*time.Minute))) {
		t.Fatal("UTC day rolled without local roll")
	}
	d.MarkChecked(snapshot)
	if d.UnchangedSinceLastCheck(At(8, "{}", t0)) {
		t.Fatal("usage arriving midcheck must recheck")
	}
	if !d.UnchangedSinceLastCheck(snapshot) {
		t.Fatal("mark must retain caller precheck stamp")
	}
}
