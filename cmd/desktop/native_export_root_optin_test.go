package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/signal"
	"otto/internal/adoption"
	"otto/internal/desktop/ownedchild"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Opt-in ROOT acceptance ONLY. Ordinary tests never launch WebKit. The root
// driver owns fresh synthetic A and selects an actually built desktop binary.
func TestNativeExportRootCapturePipeline(t *testing.T) {
	path := os.Getenv("OTTO_NATIVE_EXPORT_ROOT_FIXTURE")
	if path == "" {
		t.Skip("root-owned synthetic installed-WebKit gate only")
	}
	lifetime, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(lifetime, 150*time.Second)
	defer cancel()
	raw, e := nativeExportReadPrivate(ctx, path, 65536)
	if e != nil {
		t.Fatal(e)
	}
	var fixture struct {
		Options                  nativeExportCaptureOptions
		ExpectedSnapshot, Output string
	}
	if e = nativeExportDecode(raw, &fixture); e != nil {
		t.Fatal(e)
	}
	expected, e := nativeExportReadPrivate(ctx, fixture.ExpectedSnapshot, 256*1024*1024)
	if e != nil {
		t.Fatal(e)
	}
	selected, e := ownedchild.CaptureArtifact(ctx, fixture.Options.Desktop.Path)
	if e != nil || selected != fixture.Options.Desktop {
		t.Fatal("root-selected finished desktop changed", e)
	}
	generation := strings.Repeat("a", 64)
	owner, snapshot, captureErr := captureNativeIndexedDB(ctx, generation, fixture.Options)
	if owner != nil {
		t.Cleanup(func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
			closeErr := owner.Close(closeCtx)
			cancel()
			if closeErr != nil {
				// Persisted own-UUID cleanup failure is reported, never called a pass. If
				// any ORIGINAL process is still unproved, keep its concrete owner alive.
				for {
					unproved := false
					for _, executor := range owner.executors {
						joinCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						joinErr := executor.Close(joinCtx)
						cancel()
						if joinErr != nil {
							unproved = true
						}
					}
					if !unproved {
						break
					}
					_ = nativeExportWriteExclusive(filepath.Join(owner.root, "original-owner-retained.json"), []byte(`{"held":true}`), 0600)
					time.Sleep(time.Second)
				}
				t.Error("own public UUID cleanup failed; original processes joined; private capture retained", closeErr)
			}
		})
	}
	if captureErr != nil {
		if owner != nil {
			t.Logf("private native owner diagnostics: %s", owner.root)
		}
		t.Fatal(captureErr)
	}
	if snapshot == nil || snapshot.wire != string(expected) || !owner.closed || !owner.removed || len(owner.phaseReceipts) != 3 {
		t.Fatal("actual installed export wire/cleanup/phase mismatch")
	}
	for index, operation := range []string{"prepare", "export", "cleanup"} {
		receipt := owner.phaseReceipts[index]
		if receipt.Operation != operation || !receipt.OriginalJoined || receipt.ExitCode != 0 || receipt.OriginalPID <= 0 {
			t.Fatal("original native phase not proved", operation)
		}
	}
	scalar := []byte(`{"generation":"` + generation + `","records":[{"storage":"localStorage","key":"otto_theme","value":"warm"}]}`)
	artifact, e := snapshot.envelope(scalar, generation, "http://127.0.0.1:7700", "http://127.0.0.1:17700")
	if e != nil {
		t.Fatal(e)
	}
	selection := adoption.HostSelection{Generation: generation, ContinuityVersion: 2, EnvelopeJSON: string(artifact.EnvelopeJSON), EnvelopeSHA256: artifact.EnvelopeSHA256, TypedPlanSHA256: artifact.TypedPlanSHA256, IndexedDBSHA256: artifact.IndexedDBSHA256, SourceAPIOrigin: "http://127.0.0.1:7700", TargetAPIOrigin: "http://127.0.0.1:17700"}
	if e = adoption.ValidateContinuitySelection(selection); e != nil {
		t.Fatal(e)
	}
	report := struct {
		Passed                       bool                       `json:"passed"`
		OwnerRoot                    string                     `json:"owner_root"`
		SnapshotSHA256               string                     `json:"snapshot_sha256"`
		EnvelopeSHA256               string                     `json:"envelope_sha256"`
		TypedPlanSHA256              string                     `json:"typed_plan_sha256"`
		NativeProofSHA256            string                     `json:"native_proof_sha256"`
		AllOriginalPhasesJoined      bool                       `json:"all_original_phases_joined"`
		OwnPublicUUIDRemoved         bool                       `json:"own_public_uuid_removed"`
		FullPreparedStartupQualified bool                       `json:"full_prepared_startup_qualified"`
		Phases                       []nativeExportPhaseReceipt `json:"phases"`
	}{true, owner.root, artifact.IndexedDBSHA256, artifact.EnvelopeSHA256, artifact.TypedPlanSHA256, snapshot.proofSHA256, true, true, false, owner.phaseReceipts}
	out, e := json.Marshal(report)
	if e != nil {
		t.Fatal(e)
	}
	if e = nativeExportWriteExclusive(fixture.Output, out, 0600); e != nil {
		t.Fatal(e)
	}
	// This is actual capture/native/constructor acceptance, not normal first
	// activation/restart of a full Prepared account profile.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal(ctx.Err())
	}
}
