package recap

import (
	"context"
	"testing"
	"time"
)

func TestSummaryEmptyActualArchiveFailsAsynchronouslyAndCancelPersists(t *testing.T) {
	disk, a, _ := archiveFixture(t)
	defer disk.Close(context.Background())
	id, owner := a.Metadata().ID, a.Metadata().OwnerID
	if e := disk.QueueSummary(context.Background(), id, "foreign"); e == nil {
		t.Fatal("foreign owner admitted")
	}
	if e := disk.QueueSummary(context.Background(), id, owner); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		m := a.Metadata()
		if m.SummaryStatus == SummaryError {
			if m.SummaryError == nil {
				t.Fatal("failure reason absent")
			}
			if e := disk.CancelSummary(id, owner); e != nil {
				t.Fatal(e)
			}
			m = a.Metadata()
			if m.SummaryStatus != SummaryCancelled || m.SummaryError == nil {
				t.Fatal("cancel changed source retained error")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("actual empty summary failed to persist error")
}
func TestSummaryStoreCloseRefusesFutureOwnedJobs(t *testing.T) {
	disk, a, _ := archiveFixture(t)
	if e := disk.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := disk.QueueSummary(context.Background(), a.Metadata().ID, a.Metadata().OwnerID); e == nil {
		t.Fatal("closed store admitted new work")
	}
}
