package browser

import (
	"encoding/json"
	"errors"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestSurfaceRetirementCanCancelOriginalEvaluationsAtPendingCapacity(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("pending-capacity")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	f.open("open", lifetime, *resumed.Epoch, "1")
	for count := 1; count <= SurfaceDataPendingLimit; count++ {
		args := commandArgs("eval", lifetime, *resumed.Epoch, strconv.Itoa(count+1), "eval", "t0")
		args["js"] = "document.title"
		job := f.start("browser_surface_command", args)
		deadline := time.Now().Add(time.Second)
		for {
			// Observe the actual original native ACK, not just callback entry.
			// Evaluation results remain pending in the controlled native port.
			f.backend.presentationMu.Lock()
			record := f.backend.surfaces.lifetimes[lifetime]
			accepted := f.backend.surfaces.pending == count && record.busy == nil
			f.backend.presentationMu.Unlock()
			if accepted {
				break
			}
			select {
			case reply := <-job.result:
				t.Fatalf("evaluation %d ended before capacity was established: %s %v", count, reply.raw, reply.err)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("evaluation %d never acknowledged its original native entry", count)
			}
			runtime.Gosched()
		}
	}
	if SurfaceDataPendingLimit != 255 || SurfacePendingLimit != 256 {
		t.Fatal("data headroom must remain inside the unchanged total owner bound")
	}
	before := f.platform.commandEntries.Load()
	extra := commandArgs("excess-eval", lifetime, *resumed.Epoch, strconv.Itoa(SurfaceDataPendingLimit+2), "eval", "t0")
	extra["js"] = "document.title"
	if raw, err := f.dispatch("browser_surface_command", extra); !errors.Is(err, ErrPresentationCapacity) {
		t.Fatalf("saturated data quota accepted a further data owner: %s %v", raw, err)
	}
	if f.platform.commandEntries.Load() != before {
		t.Fatal("data capacity refusal still entered native evaluation")
	}
	raw, err := f.dispatch("browser_surface_transition", transitionArgs("retire", lifetime, "2", "retired"))
	if err != nil {
		t.Fatal("pending result capacity prevented the control operation needed to cancel those original results", err)
	}
	var receipt surfaceReceipt
	if err := json.Unmarshal(raw, &receipt); err != nil || receipt.State != "retired" || receipt.Epoch != nil {
		t.Fatalf("wrong capacity retirement receipt: %s %v", raw, err)
	}
	if got := int(f.platform.evalCancels.Load()); got != SurfaceDataPendingLimit {
		t.Fatalf("retirement canceled %d original evaluations; want %d", got, SurfaceDataPendingLimit)
	}
	f.backend.presentationMu.Lock()
	pending := f.backend.surfaces.pending
	dataPending := f.backend.surfaces.dataPending
	f.backend.presentationMu.Unlock()
	if pending != 0 {
		t.Fatalf("retirement acknowledged with %d original owners still pending", pending)
	}
	if dataPending != 0 {
		t.Fatalf("retirement leaked %d original data quota reservations", dataPending)
	}
}
