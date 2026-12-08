package recap

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRootOnlyRecapSummaryUsesActualPrivateCodexAndVerifiedReferences(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_RECAP_PROCESS") != "1" {
		t.Skip("root-only owned summary child")
	}
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\n/bin/cat >/dev/null\nprintf '%s' '{\"overview\":\"owned summary\",\"decisions\":[],\"actions\":[],\"open_questions\":[],\"coverage\":[],\"source_event_ids\":[1,999,1]}'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	disk, a, _ := archiveFixture(t)
	defer disk.Close(context.Background())
	appendGap(t, a, 2)
	if e := disk.QueueSummary(context.Background(), a.Metadata().ID, "alice"); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m := a.Metadata()
		if m.SummaryStatus == SummaryError {
			t.Fatal("owned summary process failed")
		}
		if m.SummaryStatus == SummaryReady {
			d, e := a.Detail(0, 100)
			if e != nil || d.Draft == nil || d.Draft.Overview != "owned summary" || len(d.Draft.SourceEventIDs) != 1 || d.Draft.SourceEventIDs[0] != 1 || m.SummaryThroughSeq == nil || *m.SummaryThroughSeq != 1 {
				t.Fatal("saved draft/reference bounds mismatch", e)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("summary did not complete")
}
func TestRootOnlyRecapSummaryCancelAndStoreCloseJoinOwnedChild(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_RECAP_PROCESS") != "1" {
		t.Skip("root-only owned summary child")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := "#!/bin/sh\nprintf '%s' \"$$\" > '" + pidFile + "'\nexec /bin/sleep 30\n"
	if e := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	disk, a, _ := archiveFixture(t)
	defer disk.Close(context.Background())
	appendGap(t, a, 2)
	if e := disk.QueueSummary(context.Background(), a.Metadata().ID, "alice"); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	var pid int
	for time.Now().Before(deadline) {
		if b, e := os.ReadFile(pidFile); e == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			if pid > 0 {
				break
			}
		}
		time.Sleep(time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("owned summary child not started")
	}
	if e := disk.CancelSummary(a.Metadata().ID, "alice"); e != nil {
		t.Fatal(e)
	}
	if e := disk.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatal("owned summary child survived joined store close")
	}
	if a.Metadata().SummaryStatus != SummaryCancelled {
		t.Fatal("canceled result overwrote source canceled state")
	}
}
