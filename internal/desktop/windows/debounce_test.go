package windows

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type snapshotNative struct {
	testNative
	reads atomic.Int32
}

func (n *snapshotNative) Windows(ctx context.Context) ([]Window, error) {
	n.reads.Add(1)
	return n.testNative.Windows(ctx)
}
func TestMoveResizeStormUsesSource400msTrailingSnapshot(t *testing.T) {
	native := &snapshotNative{testNative: testNative{live: []Window{{Frame: Frame{Label: "main", W: 1280, H: 800}}}}}
	path := filepath.Join(t.TempDir(), "windows.json")
	controller := New(path, native, nil, nil)
	defer controller.Stop()
	controller.ScheduleSnapshot(context.Background())
	time.Sleep(200 * time.Millisecond)
	controller.ScheduleSnapshot(context.Background())
	time.Sleep(300 * time.Millisecond)
	if native.reads.Load() != 0 {
		t.Fatal("saved before 400ms from final geometry event")
	}
	deadline := time.Now().Add(time.Second)
	for native.reads.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if native.reads.Load() != 1 {
		t.Fatalf("move storm saved %d times", native.reads.Load())
	}
	// Read the registry through its synchronization boundary before inspecting disk.
	if _, err := controller.WindowsRegistry(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := Load(path); len(got.Windows) != 1 || got.Windows[0].Label != "main" {
		t.Fatal(got)
	}
}
func TestStoppedAndCanceledSnapshotNeverCallsNativeFactory(t *testing.T) {
	native := &snapshotNative{}
	controller := New(filepath.Join(t.TempDir(), "windows.json"), native, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	controller.ScheduleSnapshot(ctx)
	cancel()
	controller.ScheduleSnapshot(context.Background())
	controller.Stop()
	if _, err := controller.NewWindow(context.Background()); err == nil {
		t.Fatal("stopped owner created native window")
	}
	time.Sleep(450 * time.Millisecond)
	if native.reads.Load() != 0 {
		t.Fatal("teardown/cancellation still accessed native objects")
	}
}
