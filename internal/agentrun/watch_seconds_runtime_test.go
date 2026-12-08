//go:build otto_review_runtime

package agentrun

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestSourceReviewWideTimeoutObservesRealOwnedWatchCancellation(t *testing.T) {
	f := newManagedFixture(t, nil)
	result, e := f.service.RunSessionTurn(context.Background(), f.ws, f.user, f.request("ready"))
	if e != nil {
		t.Fatal(e)
	}
	row, e := f.manager.Get(context.Background(), result.SessionID)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	seconds := uint64(math.MaxUint64)
	out := f.service.WatchForResult(ctx, WatchRequest{SessionID: row.ID, Provider: row.Provider, CWD: row.CWD, OutPath: t.TempDir() + "/absent", Timeout: -time.Second, TimeoutSeconds: &seconds, WaitingIdle: 0, StuckIdle: time.Hour})
	if out.Reason != Stopped {
		t.Fatal("wide budget wrapped into immediate timeout", out)
	}
}
