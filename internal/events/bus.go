package events

import (
	"context"
	"errors"
	"sync"
)

// DefaultCapacity is used by both boot's daemon bus and ws_fanout's socket ring.
const DefaultCapacity = 1024

type Bus struct {
	mu        sync.Mutex
	internal  *ring[Event]
	sockets   *ring[Item]
	pumpDone  chan struct{}
	closed    bool
	closeOnce sync.Once
}

func NewBus(capacity int) (*Bus, error) {
	r, err := newRing[Event](capacity)
	if err != nil {
		return nil, err
	}
	return &Bus{internal: r}, nil
}

type Subscription struct{ receiver *receiver[Event] }

func (b *Bus) Subscribe() *Subscription { return &Subscription{receiver: b.internal.subscribe()} }
func (s *Subscription) Close()          { s.receiver.close() }
func (s *Subscription) Recv(ctx context.Context) (Event, error) {
	e, err := s.receiver.recv(ctx)
	if err != nil {
		return nil, err
	}
	return e.Clone(), nil
}
func (s *Subscription) TryRecv() (Event, error) {
	e, err := s.receiver.tryRecv()
	if err != nil {
		return nil, err
	}
	return e.Clone(), nil
}
func (b *Bus) Publish(event Event) (int, error) {
	if event == nil {
		return 0, ErrInvalidEvent
	}
	return b.internal.send(event.Clone())
}

// Item is either a shared event Frame or an upstream pump loss notification.
// Per-socket losses are returned separately as *LaggedError by Recv/TryRecv.
type Item struct {
	Frame   *Frame
	Skipped uint64
}
type SocketSubscription struct{ receiver *receiver[Item] }

func (s *SocketSubscription) Close()                                 { s.receiver.close() }
func (s *SocketSubscription) Recv(ctx context.Context) (Item, error) { return s.receiver.recv(ctx) }
func (s *SocketSubscription) TryRecv() (Item, error)                 { return s.receiver.tryRecv() }

// SubscribeSocket starts one shared pump on first use. The pump remains an
// internal subscriber even when all sockets leave, matching the source hub.
func (b *Bus) SubscribeSocket() *SocketSubscription {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sockets == nil {
		b.sockets, _ = newRing[Item](DefaultCapacity)
		b.pumpDone = make(chan struct{})
		if b.closed {
			b.sockets.close()
			close(b.pumpDone)
		} else {
			source := b.Subscribe()
			go b.pump(source, b.sockets, b.pumpDone)
		}
	}
	return &SocketSubscription{receiver: b.sockets.subscribe()}
}

func (b *Bus) pump(source *Subscription, sockets *ring[Item], done chan struct{}) {
	defer close(done)
	defer sockets.close()
	defer source.Close()
	for {
		event, err := source.Recv(context.Background())
		if err == nil {
			if sockets.count() != 0 {
				// Recv already transferred an owned clone; the Frame shares it.
				_, _ = sockets.send(Item{Frame: &Frame{event: event}})
			}
			continue
		}
		var lag *LaggedError
		if errors.As(err, &lag) {
			_, _ = sockets.send(Item{Skipped: lag.Skipped})
			continue
		}
		return
	}
}

func (b *Bus) PublishStream(event Event) error {
	if event == nil {
		return ErrInvalidEvent
	}
	if !event.IsStreaming() {
		return ErrNotStreaming
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	// With no hub or no socket readers, do not serialize or retain anything.
	if b.sockets == nil || b.sockets.count() == 0 {
		return nil
	}
	_, err := b.sockets.send(Item{Frame: NewFrame(event)})
	if errors.Is(err, ErrNoSubscribers) {
		return nil
	}
	return err
}

// Close replaces Rust's last-sender drop: drain the internal pump and close its
// fanout before returning. Receivers may drain retained items, then see Closed.
func (b *Bus) Close() {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		b.closed = true
		b.internal.close()
		done := b.pumpDone
		b.mu.Unlock()
		if done != nil {
			<-done
		}
	})
}
