package workflowhttp

import (
	"context"
	"encoding/json"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func TestCapturedHomeClonedForTildeWithoutChangingLocationAuthority(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	home := t.TempDir()
	captured := home
	f.o.Home = &captured
	h, e := New(f.o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	captured = t.TempDir() // caller mutation cannot change trusted construction value
	ws, e := f.o.Workspaces.Get(ctx, f.ws)
	if e != nil {
		t.Fatal(e)
	}
	other, e := f.o.Workspaces.Create(ctx, "other", t.TempDir(), f.other.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: other.ID, Name: "captured", Path: filepath.Join(home, "registered")})
	if e != nil {
		t.Fatal(e)
	}
	raw := json.RawMessage(`{"working_directory":"~/registered/new-child"}`)
	if e = h.location(ctx, ws, raw, false); e != nil {
		t.Fatal("captured HOME registered any-workspace rejected", e)
	}
	raw = json.RawMessage(`{"working_directory":"relative"}`)
	if e = h.location(ctx, ws, raw, false); e == nil {
		t.Fatal("relative path accepted")
	}
	// A missing outside directory with .. is rejected before any Git subprocess.
	raw = json.RawMessage(`{"working_directory":"~/unregistered/../missing"}`)
	if e = h.location(ctx, ws, raw, false); e == nil {
		t.Fatal("captured HOME widened authority")
	}
}
