package channels

import (
	"context"
	"testing"
	"time"
)

func TestSourceInboundFIFOReservationOrderPrecedesPreparation(t *testing.T) {
	var queues receiveFIFO[string]
	first := queues.reserve("thread")
	second := queues.reserve("thread")
	third := queues.reserve("thread")
	if err := first.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	thirdReady := make(chan struct{})
	go func() {
		if err := third.Wait(context.Background()); err != nil {
			t.Error(err)
		}
		close(thirdReady)
	}()
	first.Close()
	if err := second.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-thirdReady:
		t.Fatal("third leapfrogged second")
	case <-time.After(20 * time.Millisecond):
	}
	second.Close()
	<-thirdReady
	third.Close()
	if len(queues.entries) != 0 {
		t.Fatal("idle keys retained")
	}
}
func TestSourceInboundSlowConversationDoesNotBlockAnotherAndCancellationPrunes(t *testing.T) {
	var queues receiveFIFO[string]
	a := queues.reserve("a")
	defer a.Close()
	if err := a.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := queues.reserve("b")
	if err := b.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.Close()
	canceled := queues.reserve("a")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := canceled.Wait(ctx); err != context.Canceled {
		t.Fatal(err)
	}
	next := queues.reserve("a")
	a.Close()
	if err := next.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	next.Close()
	if len(queues.entries) != 0 {
		t.Fatal("cancel left queue entries")
	}
}
