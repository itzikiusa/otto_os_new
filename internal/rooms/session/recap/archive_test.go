package recap

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func archiveMetadata(owner string) Metadata {
	return Metadata{ID: uuid.NewString(), OwnerID: owner, RoomID: uuid.NewString(), SessionID: "session", SessionTitle: "Session", CreatedAt: "2026-10-24T00:00:00+00:00", UpdatedAt: "2026-10-24T00:00:00+00:00", Status: Capturing, CaptureEpoch: 2, QuotaBytes: Quota, SpeechError: stringPtr("Unavailable"), SummaryStatus: SummaryIdle}
}
func stringPtr(s string) *string { return &s }
func archiveFixture(t *testing.T) (*Store, *Archive, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "archives")
	store, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	a, err := store.Create(archiveMetadata("alice"))
	if err != nil {
		t.Fatal(err)
	}
	return store, a, root
}
func appendGap(t *testing.T, a *Archive, epoch uint64) {
	t.Helper()
	if err := a.Append(epoch, Gap("speech", nil, nil, "Recognizer unavailable")); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveOwnerIsolationRestartAndPagination(t *testing.T) {
	s, a, root := archiveFixture(t)
	id := a.Metadata().ID
	appendGap(t, a, 2)
	appendGap(t, a, 2)
	if _, err := s.Get(id, "bob"); err == nil {
		t.Fatal("foreign owner admitted")
	}
	if _, err := s.Get("../../etc/passwd", "alice"); err == nil {
		t.Fatal("path escaped archive")
	}
	p, err := a.Detail(0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Events) != 1 || p.NextCursor == nil || *p.NextCursor != 1 {
		t.Fatal("first page")
	}
	reopened, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	a, err = reopened.Get(id, "alice")
	if err != nil {
		t.Fatal(err)
	}
	m := a.Metadata()
	if m.Status != Stopped || m.CaptureEpoch != 3 {
		t.Fatal("restart normalization")
	}
	p, err = a.Detail(1, 1)
	if err != nil || len(p.Events) != 1 || p.Events[0].Seq != 2 {
		t.Fatal("restart pagination", err)
	}
	if a.Accepts(2) {
		t.Fatal("restart retained capture authority")
	}
}

func TestArchiveQuotaRejectsBeforeWritingAndSummaryChecksSize(t *testing.T) {
	s, _, _ := archiveFixture(t)
	m := archiveMetadata("alice")
	m.QuotaBytes = 1
	a, err := s.Create(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Append(2, Gap("speech", nil, nil, "missing")); err == nil {
		t.Fatal("quota ignored")
	}
	info, err := os.Stat(filepath.Join(a.path, "events.jsonl"))
	if err != nil || info.Size() != 0 {
		t.Fatal("quota wrote journal")
	}
	f, err := os.OpenFile(filepath.Join(a.path, "events.jsonl"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(3*1024*1024 + 1)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.state.journalBytes = 3*1024*1024 + 1
	a.mu.Unlock()
	if _, err := a.SummaryEvents(); err == nil || !strings.Contains(err.Error(), "Export") {
		t.Fatalf("summary limit: %v", err)
	}
}

func TestArchiveInterruptedSuffixPreservesOriginalBytesAndRecoversPrefixLazily(t *testing.T) {
	_, a, root := archiveFixture(t)
	id := a.Metadata().ID
	appendGap(t, a, 2)
	path := filepath.Join(a.path, "events.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"seq":2`)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.List("alice")) != 1 {
		t.Fatal("archive lost")
	}
	a, err = s.load(id)
	if err != nil {
		t.Fatal(err)
	}
	if a.state.indexed {
		t.Fatal("eager indexing")
	}
	a, err = s.Get(id, "alice")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := a.Detail(0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Events) != 2 || detail.Events[1].Payload.Kind() != "gap" || !bytes.Contains(detail.Events[1].Payload.raw, []byte("archive_recovery")) {
		t.Fatal("missing projected recovery gap")
	}
	current, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(current, original) {
		t.Fatal("original journal suffix changed")
	}
	events, err := a.SummaryEvents()
	if err != nil || len(events) != 2 {
		t.Fatal("summary recovery", err)
	}
	extent, tail, err := a.ExportExtent()
	if err != nil || extent >= uint64(len(original)) || !bytes.Contains(tail, []byte("archive_recovery")) {
		t.Fatal("export recovery", err)
	}
}

func TestArchiveSparseIndexAndJournalRecoveryPreserveTail(t *testing.T) {
	_, a, root := archiveFixture(t)
	id := a.Metadata().ID
	for range 300 {
		appendGap(t, a, 2)
	}
	p, err := a.Detail(257, 2)
	if err != nil || len(p.Events) != 2 || p.Events[0].Seq != 258 || p.Events[1].Seq != 259 {
		t.Fatal("sparse pagination", err)
	}
	if len(a.state.offsets) != 3 {
		t.Fatal("sparse index spacing")
	}
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	a, err = s.Get(id, "alice")
	if err != nil {
		t.Fatal(err)
	}
	p, err = a.Detail(299, 2)
	if err != nil || a.Metadata().LastSeq != 300 || p.Events[0].Seq != 300 || a.Accepts(2) {
		t.Fatal("cold tail", err)
	}
}

func TestArchiveRevocationFencesQueuedEventsWithoutWaitingForWriter(t *testing.T) {
	_, a, _ := archiveFixture(t)
	a.mu.Lock()
	a.SetCapture(3, false)
	a.mu.Unlock()
	appendGap(t, a, 2)
	if a.Metadata().LastSeq != 0 {
		t.Fatal("old epoch accepted")
	}
	a.SetCapture(4, true)
	appendGap(t, a, 2)
	if a.Metadata().LastSeq != 0 {
		t.Fatal("old epoch accepted after new active")
	}
	appendGap(t, a, 4)
	if a.Metadata().LastSeq != 1 {
		t.Fatal("current epoch refused")
	}
}

func TestArchiveRevokedSourceCannotWriteImageAfterWaitingForArchiveLock(t *testing.T) {
	_, a, _ := archiveFixture(t)
	var source atomic.Uint64
	source.Store(1)
	a.mu.Lock()
	done := make(chan error, 1)
	go func() {
		id, err := a.PutImage([]byte("image"), func() bool { return a.Accepts(2) && source.Load() == 1 })
		if err == nil && id != nil {
			err = os.ErrPermission
		}
		done <- err
	}()
	source.Store(2)
	a.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(a.path, "images"))
	if err != nil || len(entries) != 0 {
		t.Fatal("revoked image written")
	}
}

func TestArchiveRejectsArchiveSymlink(t *testing.T) {
	s, _, root := archiveFixture(t)
	id := uuid.NewString()
	if err := os.Symlink(t.TempDir(), filepath.Join(root, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(id, "alice"); err == nil {
		t.Fatal("archive symlink followed")
	}
}

func TestArchiveOneUnwritableArchiveDoesNotFailStore(t *testing.T) {
	s, a, root := archiveFixture(t)
	id := a.Metadata().ID
	if _, err := s.Create(archiveMetadata("alice")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(a.path, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(a.path, 0700)
	corrupt := filepath.Join(root, uuid.NewString())
	if err := os.Mkdir(corrupt, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corrupt, "metadata.json"), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	listed := s.List("alice")
	if len(listed) != 2 {
		t.Fatal("bad archive took down valid archives")
	}
	found := false
	for _, m := range listed {
		if m.ID == id {
			found = true
			if m.Status != Stopped {
				t.Fatal("normalization not retained in memory")
			}
		}
	}
	if !found {
		t.Fatal("unwritable archive was dropped")
	}
}

func TestArchiveFullDetailPollingReadsUnchangedBodiesEveryTick(t *testing.T) {
	for _, n := range []int{1, 100} {
		for _, size := range []int{2048, 20480} {
			t.Run(strings.Repeat("n", n/100+1)+strings.Repeat("s", size/20480+1), func(t *testing.T) {
				_, a, _ := archiveFixture(t)
				for range n {
					if err := a.Append(2, Terminal(strings.Repeat("e", size))); err != nil {
						t.Fatal(err)
					}
				}
				d := emptyDraft("Finished draft")
				raw, _ := json.Marshal(d)
				if err := os.WriteFile(filepath.Join(a.path, "draft.json"), raw, 0600); err != nil {
					t.Fatal(err)
				}
				a.io = archiveIO{}
				transferred := 0
				for range 15 {
					p, err := a.Detail(0, 100)
					if err != nil || len(p.Events) != n {
						t.Fatal("detail", err)
					}
					raw, _ := json.Marshal(p)
					transferred += len(raw)
				}
				if a.io != (archiveIO{eventOpens: 15, draftReads: 15}) || transferred < 15*n*size {
					t.Fatal("source polling cost not preserved", a.io)
				}
			})
		}
	}
}

func emptyDraft(s string) Draft {
	return Draft{Overview: s, Decisions: []string{}, Actions: []string{}, OpenQuestions: []string{}, Coverage: []string{}, SourceEventIDs: []uint64{}}
}

func TestArchiveRevisionColdPollingReadsNoBodiesOrIndexAtSmallAndLargeExtents(t *testing.T) {
	for _, n := range []int{1, 100} {
		for _, size := range []int{2048, 20480} {
			_, a, root := archiveFixture(t)
			id := a.Metadata().ID
			for range n {
				if err := a.Append(2, Terminal(strings.Repeat("e", size))); err != nil {
					t.Fatal(err)
				}
			}
			d := emptyDraft(strings.Repeat("draft", 25000))
			if err := a.WriteDraft(d); err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			a.state.metadata.Status = Stopped
			err := a.saveLocked()
			a.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			s, err := OpenStore(root)
			if err != nil {
				t.Fatal(err)
			}
			a, err = s.load(id)
			if err != nil {
				t.Fatal(err)
			}
			if a.state.indexed {
				t.Fatal("cold archive indexed")
			}
			if _, err := s.Revision(id, "bob"); err == nil {
				t.Fatal("foreign revision")
			}
			r, err := s.Revision(id, "alice")
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := json.Marshal(r)
			if r.Metadata.LastSeq != uint64(n) || len(encoded) >= 4096 || bytes.Contains(encoded, []byte(strings.Repeat("draft", 100))) {
				t.Fatal("revision leaked body or stale metadata")
			}
			for range 15 {
				r2, err := s.Revision(id, "alice")
				raw, _ := json.Marshal(r2)
				if err != nil || !bytes.Equal(raw, encoded) {
					t.Fatal("revision changed", err)
				}
			}
			if a.io != (archiveIO{}) || a.state.indexed || len(a.state.offsets) != 0 {
				t.Fatal("revision read body/index", a.io)
			}
			a, err = s.Get(id, "alice")
			if err != nil {
				t.Fatal(err)
			}
			p, err := a.Detail(0, 100)
			if err != nil || len(p.Events) != n || p.Draft == nil || p.Draft.Overview != d.Overview {
				t.Fatal("positive read control", err)
			}
			if a.io != (archiveIO{eventOpens: 2, draftReads: 1, indexBuilds: 1}) {
				t.Fatal("IO control", a.io)
			}
		}
	}
}

func TestArchiveRevisionObservesDraftReplacementRewriteRemovalAndMetadata(t *testing.T) {
	s, a, _ := archiveFixture(t)
	id := a.Metadata().ID
	appendGap(t, a, 2)
	path := filepath.Join(a.path, "draft.json")
	if err := a.WriteDraft(emptyDraft("original")); err != nil {
		t.Fatal(err)
	}
	initial, err := s.Revision(id, "alice")
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	replacement := filepath.Join(a.path, "replacement.json")
	raw, _ := json.Marshal(emptyDraft("replaced"))
	if err := os.WriteFile(replacement, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	r, err := s.Revision(id, "alice")
	if err != nil || reflect.DeepEqual(initial.DraftRevision, r.DraftRevision) || initial.EventsRevision != r.EventsRevision {
		t.Fatal("replacement revision", err)
	}
	raw, _ = json.Marshal(emptyDraft("rewritte"))
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	r2, err := s.Revision(id, "alice")
	if err != nil || reflect.DeepEqual(r.DraftRevision, r2.DraftRevision) {
		t.Fatal("rewrite revision", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r, err = s.Revision(id, "alice")
	if err != nil || r.DraftRevision != nil || initial.EventsRevision != r.EventsRevision {
		t.Fatal("removal revision", err)
	}
	a.mu.Lock()
	a.state.metadata.SummaryStatus = SummaryRunning
	a.state.metadata.SummaryError = stringPtr("Retained diagnostic")
	err = a.saveLocked()
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	r, err = s.Revision(id, "alice")
	if err != nil || r.Metadata.SummaryStatus != SummaryRunning || r.Metadata.SummaryError == nil || *r.Metadata.SummaryError != "Retained diagnostic" || r.EventsRevision != initial.EventsRevision {
		t.Fatal("metadata revision", err)
	}
	appendGap(t, a, 2)
	r, err = s.Revision(id, "alice")
	if err != nil || r.EventsRevision == initial.EventsRevision || r.Metadata.LastSeq != 2 || a.io != (archiveIO{}) {
		t.Fatal("event revision", err)
	}
}

func TestArchiveRevisionRejectsDraftSymlinksWithoutReadingTarget(t *testing.T) {
	s, a, _ := archiveFixture(t)
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("private unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(a.path, "draft.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Revision(a.Metadata().ID, "alice"); err == nil {
		t.Fatal("draft symlink accepted")
	}
	if a.io != (archiveIO{}) {
		t.Fatal("symlink opened body")
	}
}

func TestArchiveRevisionDetectsInPlaceDraftChangeWithRestoredMtime(t *testing.T) {
	s, a, _ := archiveFixture(t)
	path := filepath.Join(a.path, "draft.json")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	r, err := s.Revision(a.Metadata().ID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	r2, err := s.Revision(a.Metadata().ID, "alice")
	if err != nil || reflect.DeepEqual(r.DraftRevision, r2.DraftRevision) || r.EventsRevision != r2.EventsRevision || a.io != (archiveIO{}) {
		t.Fatal("in-place revision", err)
	}
}
