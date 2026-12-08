package history

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
	"time"
)

func TestRealScanServiceSingleFlightProgressAndShutdown(t *testing.T) {
	repo := indexFixture(t)
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	data := t.TempDir()
	root := filepath.Join(data, "e2e-transcripts", "claude", "project")
	os.MkdirAll(root, 0700)
	for _, name := range []string{"a", "b", "c"} {
		os.WriteFile(filepath.Join(root, name+".jsonl"), []byte("{}\n"), 0600)
	}
	s, e := NewIndexer(context.Background(), repo, bus, RootConfig{Env: transcript.RootsEnv{Isolated: true}, Home: t.TempDir(), DataDir: data})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if !s.Spawn(ptr("workspace")) || s.Spawn(ptr("workspace")) {
		t.Fatal("scan admission not single flight")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		ev, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		p := ev.(events.HistoryIndexProgress)
		if p.Done {
			if p.Scanned != 3 || p.Total != 3 {
				t.Fatal(p)
			}
			break
		}
	}
	s.Close()
	if s.Spawn(nil) {
		t.Fatal("scan admitted after shutdown")
	}
	rows, e := repo.List(ctx)
	if e != nil || len(rows) != 3 {
		t.Fatal(len(rows), e)
	}
}
