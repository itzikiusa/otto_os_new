package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/proof"
)

func TestProofHostSourceMediaMaintenanceActualBatchesGCAndTimerSequence(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	pack := f.create(t, r)
	ctx := context.Background()
	// Real source legacy inline storage, not pre-marked migrated rows.
	inline, err := proof.New(proof.Options{Store: f.store, Events: f.bus})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if _, err := inline.AttachMedia(ctx, pack, proof.ArtifactScreenshot, fmt.Sprint("legacy ", i), "image/png", []byte(fmt.Sprint("owned ", i)), nil, "u"); err != nil {
			t.Fatal(err)
		}
	}
	media := r.service.Repository().MediaDir()
	makeOrphan := func(body string, age time.Duration) string {
		t.Helper()
		sha := proof.BytesSHA256([]byte(body))
		p := filepath.Join(media, sha[:2], sha)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old, fresh := makeOrphan("orphan old", 2*time.Hour), makeOrphan("orphan fresh", time.Minute)
	waits := []time.Duration{}
	runProofMediaMaintenance(ctx, r.service.Repository(), func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		var migrated int
		if err := f.store.Reader.QueryRow(`SELECT count(*) FROM proof_blobs WHERE stored=1 AND length(data)=0`).Scan(&migrated); err != nil {
			t.Fatal(err)
		}
		switch len(waits) {
		case 1:
			if d != 90*time.Second || migrated != 0 {
				t.Fatal("work before source delay", d, migrated)
			}
			return true
		case 2:
			if d != 200*time.Millisecond || migrated != 8 {
				t.Fatal("source batch/yield changed", d, migrated)
			}
			return true
		case 3:
			if d != 24*time.Hour || migrated != 10 {
				t.Fatal("daily repeat before full migration", d, migrated)
			}
			return false
		default:
			t.Fatal("unbounded timer loop")
			return false
		}
	})
	if !reflect.DeepEqual(waits, []time.Duration{90 * time.Second, 200 * time.Millisecond, 24 * time.Hour}) {
		t.Fatal(waits)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old unreferenced file retained", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh file removed", err)
	}
	files, _ := r.service.Repository().MediaStoreSize()
	if files != 11 {
		t.Fatal("migrated references not retained", files)
	}
}

func TestProofHostCloseCancelsAndJoinsInitialMaintenanceTimer(t *testing.T) {
	f := newProofHostFixture(t)
	r := f.compose(t)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.maintenanceDone:
	default:
		t.Fatal("source maintenance outlived borrowed dependencies")
	}
}
