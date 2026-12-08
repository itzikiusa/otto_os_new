package sessionmanager

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
)

// The capture retry has no candidate to claim. Historical, durable provider
// claims must not add one freshly allocated Go string/row on every retry.
// Both samples use the real manager, private SQLite repository, and real empty
// Codex transcript root; no replacement scanner or repository is installed.
func TestCaptureRetryAllocationDoesNotScaleWithUnrelatedClaims(t *testing.T) {
	m, repo, ws, _ := parityCaptureFixture(t)
	ctx := context.Background()
	row := parityUncapturedRow(t, repo, ws, "empty candidate retry")
	slot := m.slot(row.ID)
	slot.lifecycle.Lock()
	defer slot.lifecycle.Unlock()
	attempt := func() {
		if sid := m.lateCaptureProviderID(ctx, row); sid != "" {
			t.Fatalf("empty transcript tree invented a provider claim: %q", sid)
		}
	}
	baseline := testing.AllocsPerRun(3, attempt)
	const historicalClaims = 512
	for i := 0; i < historicalClaims; i++ {
		sid := fmt.Sprintf("historical-conversation-%04d", i)
		_, err := repo.Create(ctx, sessionsrepo.NewSession{
			WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "codex",
			Title: "historical claim", CWD: ws.RootPath, CreatedBy: "owner",
			ProviderSessionID: &sid, Meta: []byte(`{}`),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	after := testing.AllocsPerRun(3, attempt)
	// Allow fixed bookkeeping variation; 512 durable unrelated claims must not
	// produce a per-row allocation slope. This is an allocation-count check,
	// not a timing threshold and not a substitute for root's N-agent CPU/RSS run.
	if after > baseline+128 {
		t.Fatalf("empty capture retries allocate with historical claim count: H=0 %.0f allocations, H=%d %.0f; delta must be <=128", baseline, historicalClaims, after)
	}
}

// Filtering historical claims must still happen before sole-candidate and
// ambiguity decisions. Archive/exit status never releases a provider claim.
func TestCaptureSelectionRetainsArchivedHistoricalClaimExclusion(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	ctx := context.Background()
	prior := parityUncapturedRow(t, repo, ws, "historical owner")
	oldSID := "d18686aa-809b-4e56-90ff-6e533408b559"
	ownSID := "e18686aa-809b-4e56-90ff-6e533408b559"
	if err := repo.SetProviderSession(ctx, prior.ID, oldSID); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetArchived(ctx, prior.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateStatus(ctx, prior.ID, sessionmodel.Exited); err != nil {
		t.Fatal(err)
	}
	row := parityUncapturedRow(t, repo, ws, "new owner")
	parityWriteRollout(t, root, ws.RootPath, oldSID, "previous private conversation", "user")
	ownPath := parityWriteRollout(t, root, ws.RootPath, ownSID, "current private conversation", "user")
	slot := m.slot(row.ID)
	slot.lifecycle.Lock()
	got := m.lateCaptureProviderID(ctx, row)
	slot.lifecycle.Unlock()
	if got != ownSID {
		t.Fatalf("historical claim filtering changed selection: got %q, want %q", got, ownSID)
	}
	saved, err := repo.TranscriptPath(ctx, row.ID)
	if err != nil || saved == nil || *saved != ownPath {
		t.Fatalf("captured path=%v err=%v, want %q", saved, err, ownPath)
	}
}

func TestCaptureConcurrentCandidatesRetainSingleClaimant(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	ctx := context.Background()
	a := parityUncapturedRow(t, repo, ws, "contender A")
	b := parityUncapturedRow(t, repo, ws, "contender B")
	sid := "f18686aa-809b-4e56-90ff-6e533408b559"
	parityWriteRollout(t, root, ws.RootPath, sid, "shared sole candidate", "user")
	start := make(chan struct{})
	results := make(chan string, 2)
	var wg sync.WaitGroup
	for _, row := range []sessionmodel.Session{a, b} {
		slot := m.slot(row.ID)
		wg.Add(1)
		go func(row sessionmodel.Session, slot *sessionState) {
			defer wg.Done()
			<-start
			slot.lifecycle.Lock()
			results <- m.lateCaptureProviderID(ctx, row)
			slot.lifecycle.Unlock()
		}(row, slot)
	}
	close(start)
	wg.Wait()
	close(results)
	claimed := 0
	for result := range results {
		if result == sid {
			claimed++
		} else if result != "" {
			t.Fatalf("invented claim %q", result)
		}
	}
	if claimed != 1 {
		t.Fatalf("one disk candidate acquired %d claims, want one", claimed)
	}
	persisted := 0
	for _, row := range []sessionmodel.Session{a, b} {
		saved, err := repo.Get(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if saved.ProviderSessionID != nil {
			if *saved.ProviderSessionID != sid {
				t.Fatalf("invented persisted claim %q", *saved.ProviderSessionID)
			}
			persisted++
		}
	}
	if persisted != 1 {
		t.Fatalf("persisted %d claimants, want one", persisted)
	}
}

func TestCaptureManyCandidatesCannotBecomeSoleThroughTruncation(t *testing.T) {
	m, repo, ws, root := parityCaptureFixture(t)
	row := parityUncapturedRow(t, repo, ws, "many candidates")
	for i := 0; i < 129; i++ {
		sid := fmt.Sprintf("a18686aa-809b-4e56-90ff-%012d", i)
		parityWriteRollout(t, root, ws.RootPath, sid, "ambiguous private conversation", "user")
	}
	slot := m.slot(row.ID)
	slot.lifecycle.Lock()
	got := m.lateCaptureProviderID(context.Background(), row)
	slot.lifecycle.Unlock()
	if got != "" {
		t.Fatalf("129 unclaimed candidates must remain ambiguous: got %q", got)
	}
	parityRequireUncaptured(t, repo, row.ID)
}
