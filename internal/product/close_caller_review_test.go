package product

import (
	"context"
	"errors"
	"testing"
	"time"
)

type reviewBlockingCloser struct {
	blenderMock
	entered, release chan struct{}
}

func (m *reviewBlockingCloser) Close(context.Context) error {
	select {
	case m.entered <- struct{}{}:
	default:
	}
	<-m.release
	return nil
}
func TestReviewConcurrentBlenderCloseReleasesExpiredCaller(t *testing.T) {
	m := &reviewBlockingCloser{entered: make(chan struct{}, 1), release: make(chan struct{})}
	s, _, _, _ := blenderFixture(t, &m.blenderMock)
	s.options.Executor = m
	first := make(chan error, 1)
	go func() { first <- s.Close(context.Background()) }()
	select {
	case <-m.entered:
	case <-time.After(time.Second):
		t.Fatal("first Close not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	second := make(chan error, 1)
	go func() { second <- s.Close(ctx) }()
	select {
	case err := <-second:
		close(m.release)
		<-first
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(50 * time.Millisecond):
		close(m.release)
		<-first
		<-second
		t.Fatal("expired concurrent Close caller blocked behind closeMu before context check")
	}
}
