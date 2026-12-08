package pty

import (
	"errors"
	"sync"
	"testing"
)

func TestRoomOutputReadinessAndPendingDoNotConsume(t *testing.T) {
	h := newOutputHub()
	s := h.subscribe()
	defer s.Close()
	if s.Pending() {
		t.Fatal("new receiver has pending data")
	}
	select {
	case <-s.Ready():
		t.Fatal("empty receiver already ready")
	default:
	}
	h.publish([]byte("one"))
	if !s.Pending() {
		t.Fatal("pending publication absent")
	}
	select {
	case <-s.Ready():
	default:
		t.Fatal("publication did not wake receiver")
	}
	for range 3 {
		if !s.Pending() {
			t.Fatal("metadata read consumed data")
		}
	}
	raw, err := s.TryRecv()
	if err != nil || string(raw) != "one" {
		t.Fatal("actual receiver body changed", err)
	}
	if s.Pending() {
		t.Fatal("drained receiver still pending")
	}
}
func TestRoomOutputLagAndCloseUseActualReceiverCursor(t *testing.T) {
	h := newOutputHub()
	s := h.subscribe()
	for range OutputCapacity + 1 {
		h.publish([]byte("body"))
	}
	if !s.Pending() {
		t.Fatal("lagged receiver must resynchronize")
	}
	_, err := s.TryRecv()
	var lag *LaggedError
	if !errors.As(err, &lag) || lag.Skipped != 1 {
		t.Fatal("pending metadata hid source lag", err)
	}
	h.close()
	if !s.Pending() {
		t.Fatal("sender closure discarded retained data")
	}
	for range OutputCapacity {
		if _, err := s.TryRecv(); err != nil {
			t.Fatal(err)
		}
	}
	if s.Pending() {
		t.Fatal("closed drained sender has data")
	}
	select {
	case <-s.Ready():
	default:
		t.Fatal("closed sender did not wake receiver")
	}
	s.Close()
	if s.Pending() {
		t.Fatal("released receiver owns pending data")
	}
	select {
	case <-s.Ready():
	default:
		t.Fatal("released receiver did not wake")
	}
}
func TestRoomOutputMetadataPublicationAndReleaseRace(t *testing.T) {
	h := newOutputHub()
	s := h.subscribe()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 1000 {
			h.publish([]byte("body"))
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			_ = s.Pending()
			_ = s.Ready()
		}
	}()
	wg.Wait()
	s.Close()
	h.close()
}
