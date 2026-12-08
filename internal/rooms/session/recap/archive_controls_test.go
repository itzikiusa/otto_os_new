package recap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveRestartSummaryNormalizationAndMetadataClone(t *testing.T) {
	_, a, root := archiveFixture(t)
	a.mu.Lock()
	a.state.metadata.SummaryStatus = SummaryQueued
	err := a.saveLocked()
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	list := s.List("alice")
	if len(list) != 1 || list[0].SummaryStatus != SummaryError || list[0].SummaryError == nil || *list[0].SummaryError != "Daemon restarted; generate the draft again" {
		t.Fatal("summary restart normalization")
	}
	*list[0].SummaryError = "changed"
	if *s.List("alice")[0].SummaryError == "changed" {
		t.Fatal("list leaked mutable metadata")
	}
}

func TestArchiveSummaryPreflightDoesNotIndexOversizedColdJournal(t *testing.T) {
	_, a, root := archiveFixture(t)
	id := a.Metadata().ID
	f, err := os.OpenFile(filepath.Join(a.path, "events.jsonl"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(3*1024*1024 + 1)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSummary(id, "alice"); err == nil || !strings.Contains(err.Error(), "Export") {
		t.Fatal("cold summary preflight", err)
	}
	a, err = s.load(id)
	if err != nil || a.state.indexed || a.io != (archiveIO{}) {
		t.Fatal("summary preflight opened journal", err)
	}
}

func TestArchiveImageAndDraftQuotaAccountingAndSourceIDValidation(t *testing.T) {
	_, a, _ := archiveFixture(t)
	id, err := a.PutImage([]byte("image"), func() bool { return true })
	if err != nil || id == nil {
		t.Fatal(err)
	}
	if a.Metadata().BytesUsed != 5 {
		t.Fatal("image byte accounting")
	}
	body, err := a.Image(*id)
	if err != nil || string(body) != "image" {
		t.Fatal("image body", err)
	}
	if _, err := a.Image("../outside"); err == nil {
		t.Fatal("image path traversal")
	}
	event, err := Payload("screen", map[string]any{"source_id": "p", "source_generation": uint64(1), "title": "Source", "image_id": *id, "offset_ms": uint64(0), "text": "Image"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Append(2, event); err != nil {
		t.Fatal(err)
	}
	events, err := a.SummaryEvents()
	if err != nil {
		t.Fatal(err)
	}
	images, err := a.RepresentativeImages(events)
	if err != nil || len(images) != 1 || images[0] != filepath.Join(a.path, "images", *id+".jpg") {
		t.Fatal("representative image order", err)
	}
	if err := a.DiscardImage(*id, 5); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(a.path, "images", *id+".jpg")) {
		t.Fatal("owned image not removed")
	}
	before := a.Metadata().BytesUsed
	draft := emptyDraft("draft")
	raw, _ := json.Marshal(draft)
	if err := a.WriteDraft(draft); err != nil {
		t.Fatal(err)
	}
	if a.Metadata().BytesUsed != before+uint64(len(raw)) {
		t.Fatal("draft accounting")
	}
	if err := a.WriteDraft(draft); err != nil || a.Metadata().BytesUsed != before+uint64(len(raw)) {
		t.Fatal("draft overwrite counted twice", err)
	}
	a.mu.Lock()
	a.state.metadata.QuotaBytes = a.state.metadata.BytesUsed
	a.mu.Unlock()
	if err := a.WriteDraft(emptyDraft("bigger draft")); err == nil {
		t.Fatal("draft reserve ignored")
	}
}

func TestArchiveCaptureTransitionRetainsSourceControlOrdering(t *testing.T) {
	_, a, _ := archiveFixture(t)
	a.SetCapture(3, false)
	if err := a.Transition(Capture{State: Paused, Epoch: 3, Reason: stringPtr("paused")}); err != nil {
		t.Fatal(err)
	}
	m := a.Metadata()
	if m.Status != Paused || m.CaptureEpoch != 3 || m.LastSeq != 1 {
		t.Fatal("capture transition was blocked by ordinary epoch fence")
	}
	if a.Accepts(3) {
		t.Fatal("transition silently granted active capture")
	}
	if err := a.Append(3, Terminal("bytes")); err != nil {
		t.Fatal(err)
	}
	if a.Metadata().LastSeq != 1 {
		t.Fatal("paused terminal written")
	}
	a.SetCapture(4, true)
	if err := a.Append(4, Terminal("bytes")); err != nil {
		t.Fatal(err)
	}
	if a.Metadata().LastSeq != 2 {
		t.Fatal("active terminal not written")
	}
}
