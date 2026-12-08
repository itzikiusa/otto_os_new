package product

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

func TestProductScratchSweepUsesActualSessionKeepSetAndOwner(t *testing.T) {
	o, r := runtimeFixture(t)
	ctx := context.Background()
	ws, e := workspaces.New(o.Store).Create(ctx, "Scratch", t.TempDir(), "owner")
	if e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(r.options.TempDir, ScratchRoot)
	old, live := filepath.Join(root, "old"), filepath.Join(root, "live")
	for _, p := range []string{old, live} {
		if e = os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
		at := time.Now().Add(-25 * time.Hour)
		if e = os.Chtimes(p, at, at); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = sessionsrepo.New(o.Store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: "owner", Kind: sessionmodel.Agent, Provider: "claude", CWD: live, Meta: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	state := new(scratchSweepState)
	done, started := r.startScratchSweep(state, 10000)
	if !started {
		t.Fatal("sweep refused")
	}
	<-done
	if e = r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(old); !os.IsNotExist(e) {
		t.Fatal("stale dir retained", e)
	}
	if _, e = os.Stat(live); e != nil {
		t.Fatal("resumable session cwd swept", e)
	}
}
func TestProductScratchSweepThrottleAndFailedKeepQuery(t *testing.T) {
	o, r := runtimeFixture(t)
	root := filepath.Join(r.options.TempDir, ScratchRoot)
	old := filepath.Join(root, "old")
	if e := os.MkdirAll(old, 0700); e != nil {
		t.Fatal(e)
	}
	at := time.Now().Add(-25 * time.Hour)
	if e := os.Chtimes(old, at, at); e != nil {
		t.Fatal(e)
	}
	if e := o.Store.Reader.Close(); e != nil {
		t.Fatal(e)
	}
	state := new(scratchSweepState)
	done, started := r.startScratchSweep(state, 10000)
	if !started {
		t.Fatal("first sweep")
	}
	<-done
	if _, started = r.startScratchSweep(state, 10001); started {
		t.Fatal("hour throttle bypassed")
	}
	if _, started = r.startScratchSweep(state, 5000); started {
		t.Fatal("clock rollback bypassed saturating hour guard")
	}
	if e := r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(old); e != nil {
		t.Fatal("failed keep query mustskip deletion", e)
	}
}
func TestProductScratchSweepAllowsOnlyOneWorkerAcrossExpiredHour(t *testing.T) {
	o, r := runtimeFixture(t)
	o.Store.Reader.SetMaxOpenConns(1)
	conn, e := o.Store.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	state := new(scratchSweepState)
	done, started := r.startScratchSweep(state, 10000)
	if !started {
		t.Fatal("first sweep")
	}
	if _, started = r.startScratchSweep(state, 20000); started {
		t.Fatal("second sweep accepted while actual SQL reader held")
	}
	if e = conn.Close(); e != nil {
		t.Fatal(e)
	}
	<-done
	done, started = r.startScratchSweep(state, 20000)
	if !started {
		t.Fatal("expired hour refused after joined worker")
	}
	<-done
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
