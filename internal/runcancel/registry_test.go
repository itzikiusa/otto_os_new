package runcancel

import (
	"sync/atomic"
	"testing"
)

func TestSourceAFlagRegisteredByARunIsSeenByCanceller(t *testing.T) {
	r := New()
	g := r.Register("run")
	defer g.Close()
	if !r.Signal("run") {
		t.Fatal("missing flag")
	}
	if !g.IsCancelled() {
		t.Fatal("guard not canceled")
	}
	if !r.IsSignalled("run") {
		t.Fatal("registry not signaled")
	}
}
func TestSourceSignalNeverInsertsAnOrphanFlag(t *testing.T) {
	r := New()
	if r.Signal("gone") {
		t.Fatal("signaled orphan")
	}
	if r.IsLive("gone") {
		t.Fatal("orphan inserted")
	}
}
func TestSourceDroppingGuardUnregistersItsOwnFlag(t *testing.T) {
	r := New()
	r.Register("run").Close()
	r.WithFlags(func(m map[string]*atomic.Bool) {
		if len(m) != 0 {
			t.Fatal("flag remains")
		}
	})
}
func TestSourceASupersededGuardKeepsTheNewerFlag(t *testing.T) {
	r := New()
	old := r.Register("a1")
	new := r.Register("a1")
	if new.IsCancelled() {
		t.Fatal("retry inherited cancellation")
	}
	if old.Release() {
		t.Fatal("old release removed retry")
	}
	if r.Flag("a1") != new.Flag() {
		t.Fatal("wrong generation")
	}
	if !r.Signal("a1") {
		t.Fatal("Stop missed retry")
	}
	if !new.IsCancelled() {
		t.Fatal("retry not canceled")
	}
	if !new.Release() {
		t.Fatal("current release failed")
	}
	if r.IsLive("a1") {
		t.Fatal("released live")
	}
}
func TestSourceSupersededGuardDroppedAfterSuccessorFinishedIsNoop(t *testing.T) {
	r := New()
	old := r.Register("a1")
	new := r.Register("a1")
	if !new.Release() {
		t.Fatal("current release failed")
	}
	if old.Release() {
		t.Fatal("old release succeeded")
	}
	if r.IsLive("a1") {
		t.Fatal("orphan live")
	}
}
func TestSourceJoinSharesPreregisteredFlag(t *testing.T) {
	r := New()
	launch := r.Register("r")
	defer launch.Close()
	run := r.Join("r")
	defer run.Close()
	if launch.Flag() != run.Flag() {
		t.Fatal("join replaced flag")
	}
	r.Signal("r")
	if !run.IsCancelled() {
		t.Fatal("join missed signal")
	}
}
func TestSourceClaimAdmitsOneAttemptPerKey(t *testing.T) {
	r := New()
	first, ok := r.Claim("e:retry:0")
	if !ok {
		t.Fatal("first not admitted")
	}
	if g, ok := r.Claim("e:retry:0"); ok || g != nil {
		t.Fatal("duplicate admitted")
	}
	first.Close()
	g, ok := r.Claim("e:retry:0")
	if !ok {
		t.Fatal("released key unavailable")
	}
	g.Close()
}
func TestSourcePrefixOpsCoverOnlyMatchingKeys(t *testing.T) {
	r := New()
	a := r.Register("e:retry:0")
	b := r.Register("e:retry:1")
	other := r.Register("f:retry:0")
	defer other.Close()
	if !r.IsLivePrefix("e:retry:") {
		t.Fatal("prefix not live")
	}
	if r.SignalPrefix("e:retry:") != 2 {
		t.Fatal("wrong signal count")
	}
	if !a.IsCancelled() || !b.IsCancelled() {
		t.Fatal("matching flags missed")
	}
	if other.IsCancelled() {
		t.Fatal("foreign canceled")
	}
	a.Close()
	b.Close()
	if r.IsLivePrefix("e:retry:") {
		t.Fatal("released prefix live")
	}
}
func TestSourcePoisonedRegistryStillSignals(t *testing.T) {
	r := New()
	g := r.Register("run")
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic not observed")
			}
		}()
		r.WithFlags(func(map[string]*atomic.Bool) { panic("private poison") })
	}()
	if !r.Signal("run") {
		t.Fatal("registry unusable after panic")
	}
	if !g.IsCancelled() {
		t.Fatal("guard not canceled")
	}
	g.Close()
	if r.IsLive("run") {
		t.Fatal("guard not released")
	}
}
func TestRegistryConcurrentReleaseGeneration(t *testing.T) {
	var r Registry
	g := r.Register("r")
	done := make(chan bool, 2)
	go func() { done <- g.Release() }()
	go func() { done <- g.Release() }()
	a, b := <-done, <-done
	if a == b {
		t.Fatalf("release results %v %v", a, b)
	}
	g.Close()
	if r.Flag("missing") != nil || r.IsSignalled("missing") {
		t.Fatal("absent flag fabricated")
	}
	joined := r.Join("new")
	if joined.ID() != "new" {
		t.Fatal("wrong id")
	}
	joined.Close()
}
