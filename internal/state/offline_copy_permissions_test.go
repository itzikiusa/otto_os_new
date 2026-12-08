package state

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestReviewOfflineCopyOwnerOnlyWhileVacuumWrites(t *testing.T) {
	p := offlineSeed(t)
	if e := os.Chmod(p, 0600); e != nil {
		t.Fatal(e)
	}
	// Exercise real SQLite output with bounded private data. Phase observations
	// prove the initial mode without depending on the writer or scheduler speed.
	d, e := offlineRaw(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = d.Exec(`INSERT INTO blobs(data)VALUES(zeroblob(8388608))`); e != nil {
		t.Fatal(e)
	}
	d.Close()
	done := make(chan struct{})
	ready := make(chan struct{})
	joined := make(chan struct{})
	var observed atomic.Uint32
	var unsafeMode atomic.Uint32
	go func() {
		defer close(joined)
		close(ready)
		for {
			select {
			case <-done:
				return
			default:
			}
			if st, e := os.Stat(p + offlineTmpSuffix); e == nil {
				observed.Store(1)
				if st.Mode().Perm()&0077 != 0 {
					unsafeMode.Store(uint32(st.Mode().Perm()))
				}
			}
		}
	}()
	var stopOnce sync.Once
	stopObserver := func() {
		stopOnce.Do(func() {
			close(done)
			select {
			case <-joined:
			case <-time.After(5 * time.Second):
				t.Fatal("observer did not join")
			}
		})
	}
	t.Cleanup(stopObserver)
	<-ready
	if e := RequestCompaction(p); e != nil {
		t.Fatal(e)
	}
	var initial os.FileInfo
	created, written := false, false
	out := offlineCompactWith(context.Background(), p, 0, func(phase string) error {
		if phase != "copy_created" && phase != "copy_written" {
			return nil
		}
		st, err := os.Lstat(p + offlineTmpSuffix)
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("temporary copy is not regular at %s", phase)
		}
		observed.Store(1)
		if st.Mode().Perm()&0077 != 0 {
			unsafeMode.Store(uint32(st.Mode().Perm()))
		}
		if phase == "copy_created" {
			if created || st.Size() != 0 {
				return fmt.Errorf("initial copy is not uniquely observed empty")
			}
			initial, created = st, true
		} else {
			if !created || written || !os.SameFile(initial, st) || st.Size() == 0 {
				return fmt.Errorf("SQLite did not write the same privately created copy")
			}
			written = true
		}
		return nil
	})
	stopObserver()
	if !created || !written {
		t.Fatal("copy creation and completed-write permission observations missing", created, written)
	}
	if out.Kind != OfflineCompacted {
		t.Fatal(out)
	}
	if observed.Load() == 0 {
		t.Fatal("no temporary copy observed")
	}
	if mode := unsafeMode.Load(); mode != 0 {
		t.Fatalf("sensitive temporary copy was readable by group/other while VACUUM INTO ran: mode=%#o", mode)
	}
}
