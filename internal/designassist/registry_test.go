package designassist

import (
	"fmt"
	"otto/internal/core"
	"otto/internal/designhall"
	"testing"
	"time"
)

func TestSourceRegistrySingleRunReleaseAndRecentTurns(t *testing.T) {
	r := newRegistry()
	g, e := r.tryBusy("artifact", "turn:1")
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.tryBusy("artifact", "turn:2")
	contextKind(t, e, core.Conflict)
	if b := r.busyOf("artifact"); b == nil || *b != "turn:1" {
		t.Fatal(b)
	}
	g.Close()
	if r.busyOf("artifact") != nil {
		t.Fatal("busy not released")
	}
	g, e = r.tryBusy("artifact", "variants:r")
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close()
	a := designhall.DesignArtifact{ID: "artifact", WorkspaceID: "w", Studio: "frames", Format: "html", Title: "T"}
	for i := 0; i < TurnHistory+5; i++ {
		r.put(newTurn(fmt.Sprint("t", i), a, Refine, "main", nil, "claude", nil, nil, nil))
	}
	turns := r.turnsFor("artifact")
	if len(turns) != TurnHistory || turns[0].TurnID != fmt.Sprint("t", TurnHistory+4) {
		t.Fatal(turns)
	}
	updated := r.update("artifact", turns[0].TurnID, func(t *Turn) { t.Status = "done" })
	if updated == nil || updated.Status != "done" {
		t.Fatal(updated)
	}
	if r.get("artifact", "t0") != nil {
		t.Fatal("oldest turn retained")
	}
	turns[0].Status = "caller edit"
	if current := r.get("artifact", turns[0].TurnID); current == nil || current.Status != "done" {
		t.Fatal("returned mutation crossed owner", current)
	}
}
func TestSourceRegistryHistoryBoundPreservesActive(t *testing.T) {
	r := newRegistry()
	r.runs["active"] = &artifactRuns{busy: ptr("turn:x")}
	old := time.Now()
	for i := 0; i < 1024; i++ {
		r.runs[fmt.Sprint("artifact-", i)] = &artifactRuns{touched: old.Add(time.Duration(i) * time.Millisecond)}
	}
	r.pruneLocked()
	if len(r.runs) != ArtifactHistory+1 || r.runs["active"] == nil || r.runs["artifact-1023"] == nil || r.runs["artifact-0"] != nil {
		t.Fatal(len(r.runs))
	}
}
