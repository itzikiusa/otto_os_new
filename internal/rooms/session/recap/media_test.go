package recap

import (
	"context"
	"otto/internal/rooms/session/engines"
	"testing"
	"time"
)

func TestSourceFinalizationKeepsAlreadyAcceptedRecognition(t *testing.T) {
	c := NewControl(Capture{State: Capturing, Epoch: 1})
	defer c.Close()
	done := make(chan string, 1)
	gate := make(chan struct{})
	go func() {
		ctx, cancel, ok := c.WhileConsented(context.Background(), 1)
		if !ok {
			done <- "rejected"
			return
		}
		defer cancel()
		select {
		case <-gate:
			done <- "final words"
		case <-ctx.Done():
			done <- "canceled"
		}
	}()
	c.Publish(Capture{State: Finalizing, Epoch: 1})
	close(gate)
	if got := <-done; got != "final words" {
		t.Fatal(got)
	}
}
func TestSourceWithdrawalCancelsPendingRecognitionReleasesProcessor(t *testing.T) {
	c := NewControl(Capture{State: Finalizing, Epoch: 1})
	defer c.Close()
	sem := make(chan struct{}, 1)
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel, ok := c.WhileConsented(context.Background(), 1)
		if !ok {
			return
		}
		defer cancel()
		sem <- struct{}{}
		defer func() { <-sem }()
		close(started)
		<-ctx.Done()
	}()
	<-started
	c.Publish(Capture{State: Paused, Epoch: 2})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("recognition not canceled")
	}
	select {
	case sem <- struct{}{}:
		<-sem
	default:
		t.Fatal("processor not released")
	}
}
func TestSourceFinalPremuteChunkKeptPostMuteSpeechRejected(t *testing.T) {
	stop := uint64(6000)
	windows := []AudioWindow{{1000, &stop}}
	for _, v := range []struct {
		start, end uint64
		want       bool
	}{{1000, 6000, true}, {1000, 6400, true}, {1000, 7000, false}, {0, 6000, false}} {
		if AudioInterval(windows, v.start, v.end) != v.want {
			t.Fatal(v)
		}
	}
	if AudioInterval(nil, 1000, 6000) {
		t.Fatal("missing interval accepted")
	}
}
func TestSourceSequenceRefusesReplayReorderingAndTooFrequentChunks(t *testing.T) {
	var s Sequences
	for _, v := range []struct {
		key          string
		seq, at      uint64
		screen, want bool
	}{{"audio:m1", 0, 0, false, false}, {"audio:m1", 1, 1000, false, true}, {"audio:m1", 1, 2000, false, false}, {"audio:m1", 2, 500, false, false}, {"audio:m1", 2, 2000, false, true}, {"audio:m1", 1, 3000, false, false}, {"audio:m2", 1, 0, false, true}, {"screen:m1", 1, 0, true, true}, {"screen:m1", 2, 14999, true, false}, {"screen:m1", 2, 15000, true, true}} {
		if e := s.Accept(v.key, v.seq, v.at, v.screen); (e == nil) != v.want {
			t.Fatal(v, e)
		}
	}
	if v := s["audio:m1"]; v.Sequence != 2 || v.Offset != 2000 {
		t.Fatal("refusal changed guard")
	}
}
func TestSourceRejectsNonWAVAndOversizedImages(t *testing.T) {
	if e := ValidateAudio([]byte("not audio"), 1); e == nil {
		t.Fatal("invalid WAV accepted")
	}
	for _, b := range [][]byte{make([]byte, 256*1024+1), {255, 216, 255, 217}} {
		if _, _, e := engines.JPEGDimensions(b); e == nil {
			t.Fatal("invalid JPEG accepted")
		}
	}
}
func TestPublicConsentProjectionUsesOwnedSortedMemberIDs(t *testing.T) {
	c := NewConsent([]string{"z", "a"})
	if e := c.Consent("z", 1, true); e != nil {
		t.Fatal(e)
	}
	if e := c.Consent("a", 1, true); e != nil {
		t.Fatal(e)
	}
	v := c.View()
	if v.State != Ready || len(v.ConsentedMemberIDs) != 2 || v.ConsentedMemberIDs[0] != "a" {
		t.Fatal(v)
	}
	v.ConsentedMemberIDs[0] = "bad"
	if c.View().ConsentedMemberIDs[0] != "a" {
		t.Fatal("member projection shared")
	}
	if e := c.Start(1); e != nil {
		t.Fatal(e)
	}
	c.Finalize()
	if !c.Processing(1) || c.Accepts(1) {
		t.Fatal("finalizing admission differs")
	}
}
