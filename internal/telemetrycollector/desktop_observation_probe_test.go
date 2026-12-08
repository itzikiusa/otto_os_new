//go:build otto_desktop_telemetry_probe

package telemetrycollector

import (
	"context"
	"os"
	"otto/internal/processidentity"
	usageSampler "otto/internal/usage/sampler"
	"path/filepath"
	"testing"
	"time"
)

type observationRaw struct {
	desktopRawFixture
	samples int
}

func (r *observationRaw) Snapshot(_ context.Context, id processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error) {
	r.samples++
	return usageSampler.ProcessResourceSnapshot{Identity: id, Process: usageSampler.Process{Present: true, ResidentBytes: 4096}, ObservedAt: time.Now()}, true, nil
}
func TestNativeObservationUsesExistingSelectionAndRevocation(t *testing.T) {
	uid := uint32(os.Getuid())
	exe := "/owned/desktop"
	path := "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.WebContent.xpc/Contents/MacOS/com.apple.WebKit.WebContent"
	host := processidentity.Basic{PID: 40, RealUID: &uid, Executable: &exe, Birth: processidentity.Birth{Seconds: 1}}
	child := processidentity.Basic{PID: 41, RealUID: &uid, Executable: &path, Birth: processidentity.Birth{Seconds: 2}}
	foreign := child
	foreign.PID = 42
	// An unverified spelling is not the real system alias normalized by SameFile.
	cryptexPath := filepath.Join(t.TempDir(), "unverified-cryptex") + path
	cryptex := child
	cryptex.PID = 43
	cryptex.Executable = &cryptexPath
	reader := &desktopReaderFixture{ids: map[processidentity.PID]processidentity.Basic{40: host, 41: child, 42: foreign, 43: cryptex}}
	raw := &observationRaw{desktopRawFixture: desktopRawFixture{coalitions: map[processidentity.PID]uint64{40: 7, 41: 7, 42: 8, 43: 7}}}
	owner := &desktopOwnerFixture{host, make(chan struct{})}
	r := newDesktopRegistration(nil, nil, owner, host, reader, raw)
	got, e := r.ObserveNativeCohort(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	if got.Host.Identity.PID != 40 || got.Coalition != 7 || len(got.Children) != 1 || got.Children[0].Label != "ui-webcontent" || got.Children[0].Snapshot.Identity.PID != 41 || raw.samples != 2 {
		t.Fatalf("unexpected observation: %+v samples=%d", got, raw.samples)
	}

	if len(got.Candidates) != 3 || got.Candidates[0].Identity.PID != 41 || got.Candidates[0].Reason != "selected" || got.Candidates[1].Identity.PID != 42 || got.Candidates[1].Reason != "resource-coalition-mismatch" {
		t.Fatalf("missing actual candidate rejection evidence: %+v", got.Candidates)
	}
	if got.Candidates[2].Identity.PID != 43 || got.Candidates[2].SourcePathPrefix || got.Candidates[2].SourceLabel != "" || got.Candidates[2].Reason != "source-classifier-rejected" || got.Candidates[2].Coalition != 7 {
		t.Fatalf("diagnostic changed source path classifier or omitted actual coalition: %+v", got.Candidates[2])
	}
	if reader.lists != 2 {
		t.Fatal("expected existing discovery plus readonly diagnostic metadata enumeration", reader.lists)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = r.ObserveNativeCohort(canceled); e != context.Canceled {
		t.Fatal("canceled observation admitted", e)
	}
	close(owner.done)
	if _, e = r.ObserveNativeCohort(context.Background()); e == nil {
		t.Fatal("revoked registration sampled")
	}
	if raw.samples != 2 {
		t.Fatal("revocation performed raw IO")
	}
}
