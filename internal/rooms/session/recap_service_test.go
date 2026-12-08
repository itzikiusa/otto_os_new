package session

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"os"
	"otto/internal/rooms/session/engines"
	"otto/internal/rooms/session/recap"
	"otto/internal/settings"
	"path/filepath"
	"testing"
	"time"
)

func TestRecapSettingsUseSourceStrictValueShapeAndSaveOrder(t *testing.T) {
	f := actualServiceFixture(t)
	ctx := context.Background()
	c, e := f.service.RecapSettings(ctx)
	if e != nil || c.Language != "auto" || c.Threads != 2 || c.WhisperExecutable != "" {
		t.Fatal(c, e)
	}
	want := engines.Config{Language: "he", Threads: 4}
	if _, e = f.service.PutRecapSettings(ctx, want); e != nil {
		t.Fatal(e)
	}
	raw, e := settings.New(f.store).Get(ctx, "room_recap_engine")
	if e != nil || string(raw) != `{"whisper_executable":"","whisper_model":"","language":"he","threads":4}` {
		t.Fatal("saved source settings order", e)
	}
	for _, raw := range []json.RawMessage{json.RawMessage(`{"Whisper_executable":"","whisper_model":"","language":"he","threads":2}`), json.RawMessage(`{"whisper_executable":"","whisper_model":"","language":"he","threads":2,"extra":true}`), json.RawMessage(`{"whisper_executable":"","whisper_model":"","language":"he","threads":2.0}`)} {
		if e = settings.New(f.store).Put(ctx, "room_recap_engine", raw); e != nil {
			t.Fatal(e)
		}
		if _, e = f.service.RecapSettings(ctx); e == nil {
			t.Fatal("invalid stored settings accepted")
		}
	}
	if _, e = f.service.PutRecapSettings(ctx, engines.Config{WhisperExecutable: "relative", Language: "he", Threads: 2}); e == nil {
		t.Fatal("relative settings path accepted")
	}
}
func TestRecapOwnerReadsUseActualLazyArchiveStore(t *testing.T) {
	f := actualServiceFixture(t)
	ctx := context.Background()
	root := filepath.Join(f.dataDir, "room-recaps")
	if _, e := os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("constructor eagerly opened archive store")
	}
	disk, e := f.service.archiveStore()
	if e != nil {
		t.Fatal(e)
	}
	metadata := recap.Metadata{ID: uuid.NewString(), OwnerID: f.owner, RoomID: "room", SessionID: "session", SessionTitle: "Session", CreatedAt: "now", UpdatedAt: "now", Status: recap.Stopped, CaptureEpoch: 1, QuotaBytes: recap.Quota, SummaryStatus: recap.SummaryIdle}
	a, e := disk.Create(metadata)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.Append(1, recap.CaptureEvent(recap.Stopped, nil, nil)); e != nil {
		t.Fatal(e)
	}
	rows, e := f.service.Recaps(ctx, f.owner)
	if e != nil || len(rows) != 1 {
		t.Fatal(len(rows), e)
	}
	if _, e = f.service.RecapDetail(ctx, f.actor, metadata.ID, 0, 200); e == nil {
		t.Fatal("foreign archive disclosed")
	}
	detail, e := f.service.RecapDetail(ctx, f.owner, metadata.ID, 0, 200)
	if e != nil || len(detail.Events) != 1 {
		t.Fatal(e)
	}
	revision, e := f.service.RecapRevision(ctx, f.owner, metadata.ID)
	if e != nil || revision.Metadata.ID != metadata.ID {
		t.Fatal(e)
	}
	export, e := f.service.RecapExport(ctx, f.owner, metadata.ID)
	if e != nil {
		t.Fatal(e)
	}
	defer export.File.Close()
	if export.Extent == 0 {
		t.Fatal("empty real NDJSON extent")
	}
}
func TestCreateRecapOwnerRejectedBeforeNativeCapabilities(t *testing.T) {
	f := actualServiceFixture(t)
	host, e := f.service.registry.Create("session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.service.CreateRecap(context.Background(), f.actor, host.RoomID, true); e == nil {
		t.Fatal("foreign owner admitted")
	}
}
func TestServiceCloseJoinsActualCapturedArchiveWriter(t *testing.T) {
	f := actualServiceFixture(t)
	room, c, a, _ := captureFixture(t)
	f.service.registry.mu.Lock()
	f.service.registry.rooms[room.id] = room
	f.service.registry.mu.Unlock()
	f.service.mu.Lock()
	f.service.captures[c] = struct{}{}
	f.service.mu.Unlock()
	room.mu.Lock()
	_ = c.consent.Consent(room.host, 1, true)
	_ = c.consent.Start(1)
	c.publish(nil)
	room.mu.Unlock()
	locked := make(chan struct{})
	release := make(chan struct{})
	completed := make(chan struct{})
	go func() {
		defer close(completed)
		_, _ = a.AppendIf(1, recap.Terminal("eA=="), func() bool { close(locked); <-release; return true })
	}()
	<-locked
	done := make(chan error, 1)
	go func() { done <- f.service.Close(context.Background()) }()
	select {
	case <-done:
		t.Error("service close returned with captured writer still blocked")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-completed
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("service close did not join writer")
	}
	select {
	case <-c.done:
	default:
		t.Fatal("writer not joined")
	}
}
