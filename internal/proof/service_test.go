package proof

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"testing"

	"otto/internal/events"
	"otto/internal/state"
)

func proofFixture(t *testing.T) (*Service, *state.Store, *events.Bus) {
	t.Helper()
	store, err := proofFeatureOpen(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	bus, err := events.NewBus(64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	service, err := New(Options{Store: store, Events: bus})
	if err != nil {
		t.Fatal(err)
	}
	return service, store, bus
}
func TestReviewGateRealSQLiteEvidenceRerunAndTypedEvent(t *testing.T) {
	ctx := context.Background()
	service, store, bus := proofFixture(t)
	sub := bus.Subscribe()
	defer sub.Close()
	pack, err := service.Gate(ctx, WorkItemReview, "review-id", "workspace-id", "Code review", "otto")
	if err != nil || pack.Status != StatusMissing {
		t.Fatal(pack, err)
	}
	first, err := service.UpsertContentArtifact(ctx, pack, ArtifactReview, "Review findings", "Review findings: 1 unresolved (0 blocker), 0 resolved, 1 total.", ArtifactFailed, map[string]any{"open": 1, "resolved": 0, "total": 1, "blocker_count": 0}, "otto")
	if err != nil {
		t.Fatal(err)
	}
	pack, err = service.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || pack.Status != StatusFailed || pack.RiskScore != 15 || pack.DoneScore != 0 {
		t.Fatal(pack, err)
	}
	event, err := sub.TryRecv()
	if err != nil {
		t.Fatal(err)
	}
	updated, ok := event.(events.ProofPackUpdated)
	if !ok || updated.Status != "failed" || updated.ArtifactCount == nil || *updated.ArtifactCount != 1 || updated.Badges == nil {
		t.Fatal("typed proof event missing", event)
	}
	second, err := service.UpsertContentArtifact(ctx, pack, ArtifactReview, "Review findings", "Review findings: 0 unresolved (0 blocker), 1 resolved, 1 total.", ArtifactPassed, map[string]any{"open": 0, "resolved": 1, "total": 1, "blocker_count": 0}, "otto")
	if err != nil || first.ID != second.ID || first.CreatedAt != second.CreatedAt {
		t.Fatal("evidence rerun duplicated", first, second, err)
	}
	pack, err = service.RecomputeAndEmit(ctx, pack.ID)
	if err != nil || pack.Status != StatusPassed || pack.DoneScore != 100 || pack.RiskScore != 0 {
		t.Fatal("resolved review not derived passed", pack, err)
	}
	var count int
	if err := store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM proof_artifacts WHERE proof_pack_id=?", pack.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal("real artifact count", count, err)
	}
	// Ensure returns original global work-item key exactly as source, even when
	// a trusted internal caller supplies a different workspace/title later.
	again, err := service.Gate(ctx, WorkItemReview, "review-id", "other", "changed", "u")
	if err != nil || again.ID != pack.ID || again.WorkspaceID != "workspace-id" {
		t.Fatal("source ensure key semantics", again, err)
	}
}
func TestProofContentBoundaryRedactsCapsAndHashesStoredBytes(t *testing.T) {
	service, _, _ := proofFixture(t)
	ctx := context.Background()
	p, err := service.Gate(ctx, WorkItemManual, "m", "ws", "manual", "u")
	if err != nil {
		t.Fatal(err)
	}
	content := "Bearer abcdefghijklmnopqrstuvwxyz0123456789 " + strings.Repeat("é", StoreCap)
	art, err := service.UpsertContentArtifact(ctx, p, ArtifactLog, "log", content, ArtifactInfo, map[string]any{"ref_kind": "url", "truncated": false}, "u")
	if err != nil || art.ContentRef == nil || art.ContentSHA256 == nil {
		t.Fatal(art, err)
	}
	if strings.Contains(*art.ContentRef, "abcdefghijklmnopqrstuvwxyz") || !strings.HasSuffix(*art.ContentRef, "\n…(truncated)") || len(*art.ContentRef) > StoreCap+len("\n…(truncated)") {
		t.Fatal("content boundary incorrect")
	}
	digest := sha256.Sum256([]byte(*art.ContentRef))
	if *art.ContentSHA256 != fmt.Sprintf("%x", digest) {
		t.Fatal("stored hash differs")
	}
	if v, _ := metaString(art, "ref_kind"); v != "inline" {
		t.Fatal("caller metadata defeated boundary")
	}
	if v, _ := meta(art, "truncated"); v != true {
		t.Fatal("truncation flag missing")
	}
}
func TestConcurrentEnsureUsesOneActualSQLitePack(t *testing.T) {
	service, store, _ := proofFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	ids := make(chan string, 16)
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := service.Gate(ctx, WorkItemTask, "same", "ws", "task", "u")
			if err != nil {
				errs <- err
				return
			}
			ids <- p.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		}
		if id != first {
			t.Fatal("concurrent ensure split pack")
		}
	}
	var count int
	if err := store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM proof_packs").Scan(&count); err != nil || count != 1 {
		t.Fatal("ensure actual count", count, err)
	}
}
