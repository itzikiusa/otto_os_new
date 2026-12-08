// Package idedap connects the IDE session driver to a supervised DAP adapter.
package idedap

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"unicode/utf8"

	"otto/internal/lsp"
)

const maxPending = 64

type Message struct {
	Seq        int64           `json:"seq"`
	Type       string          `json:"type"`
	RequestSeq int64           `json:"request_seq,omitempty"`
	Command    string          `json:"command,omitempty"`
	Event      string          `json:"event,omitempty"`
	Arguments  json.RawMessage `json:"arguments,omitempty"`
	Success    *bool           `json:"success,omitempty"`
	Error      string          `json:"message,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

// Peer borrows the owned worker's stdio. The session must close the transport
// on cancellation to release blocking pipe I/O and join the single Serve call.
type Peer struct {
	in      *bufio.Reader
	out     io.Writer
	notices chan Message

	sendMu  sync.Mutex
	mu      sync.Mutex
	seq     int64
	pending map[int64]*Reply
	active  bool
	done    chan struct{}
	err     error

	delveStarted bool
}

func NewPeer(fromWorker io.Reader, toWorker io.Writer) *Peer {
	return &Peer{
		in: bufio.NewReader(fromWorker), out: toWorker,
		notices: make(chan Message, 16), done: make(chan struct{}), pending: make(map[int64]*Reply),
	}
}

// Notices carries adapter events and reverse requests in wire order. A caller
// handling responses must also keep this channel drained. No events are dropped.
func (p *Peer) Notices() <-chan Message { return p.notices }
func (p *Peer) Done() <-chan struct{}   { return p.done }

type Reply struct {
	peer    *Peer
	seq     int64
	command string
	ready   chan struct{}
	message Message
	err     error
}

// Await may be called after other requests have been sent. Delve may wait for
// configurationDone before responding to its already accepted launch request.
func (r *Reply) Await(ctx context.Context) (Message, error) {
	select {
	case <-r.ready:
		return r.message, r.err
	case <-ctx.Done():
		r.peer.mu.Lock()
		if r.peer.pending[r.seq] == r {
			delete(r.peer.pending, r.seq)
			r.err = ctx.Err()
			close(r.ready)
		}
		r.peer.mu.Unlock()
		<-r.ready
		return r.message, r.err
	}
}

func (p *Peer) Send(ctx context.Context, command string, arguments any) (*Reply, error) {
	if command == "" {
		return nil, errors.New("DAP request requires a command")
	}
	var raw json.RawMessage
	if arguments != nil {
		var err error
		raw, err = json.Marshal(arguments)
		if err != nil {
			return nil, err
		}
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.err != nil {
		err := p.err
		p.mu.Unlock()
		return nil, err
	}
	if len(p.pending) == maxPending {
		p.mu.Unlock()
		return nil, errors.New("too many outstanding DAP requests")
	}
	p.seq++
	reply := &Reply{peer: p, seq: p.seq, command: command, ready: make(chan struct{})}
	p.pending[reply.seq] = reply
	p.mu.Unlock()

	if err := p.write(Message{Seq: reply.seq, Type: "request", Command: command, Arguments: raw}); err != nil {
		return nil, p.finish(err)
	}
	return reply, nil
}

// RejectReverse reports a refused adapter-to-host action on the same stream.
// The local Delve session does not permit an adapter to start a terminal.
func (p *Peer) RejectReverse(ctx context.Context, request Message) error {
	if request.Type != "request" || request.Seq <= 0 || request.Command == "" {
		return errors.New("invalid reverse DAP request")
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	if p.err != nil {
		err := p.err
		p.mu.Unlock()
		return err
	}
	p.seq++
	seq := p.seq
	p.mu.Unlock()
	success := false
	if err := p.write(Message{
		Seq: seq, Type: "response", RequestSeq: request.Seq, Command: request.Command,
		Success: &success, Error: "reverse requests are unavailable for local Debug",
	}); err != nil {
		return p.finish(err)
	}
	return nil
}

func (p *Peer) write(message Message) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if len(data) > lsp.MaxBodyBytes {
		return errors.New("outgoing DAP message exceeds 16 MiB")
	}
	return lsp.WriteMessage(p.out, data)
}

// Serve reads the adapter until transport close or a terminal protocol error.
// Only this method reads the stream; stop and cleanup remain with the owner.
func (p *Peer) Serve(ctx context.Context) error {
	p.mu.Lock()
	if p.active {
		p.mu.Unlock()
		return errors.New("DAP reader already active")
	}
	p.active = true
	p.mu.Unlock()
	defer close(p.notices)
	for {
		select {
		case <-ctx.Done():
			return p.finish(ctx.Err())
		case <-p.done:
			return p.finish(io.ErrClosedPipe)
		default:
		}
		raw, err := lsp.ReadMessage(p.in)
		if err != nil {
			return p.finish(err)
		}
		var message Message
		if !utf8.Valid(raw) || json.Unmarshal(raw, &message) != nil {
			return p.finish(errors.New("invalid DAP message"))
		}
		switch message.Type {
		case "response":
			if err := p.complete(message); err != nil {
				return p.finish(err)
			}
		case "event", "request":
			if (message.Type == "event" && message.Event == "") ||
				(message.Type == "request" && (message.Command == "" || message.Seq <= 0)) {
				return p.finish(errors.New("invalid DAP notice"))
			}
			select {
			case p.notices <- message:
			case <-ctx.Done():
				return p.finish(ctx.Err())
			case <-p.done:
				return p.finish(io.ErrClosedPipe)
			default:
				return p.finish(errors.New("DAP notification queue exhausted"))
			}
		default:
			return p.finish(errors.New("unknown DAP message type"))
		}
	}
}

func (p *Peer) complete(message Message) error {
	if message.RequestSeq <= 0 || message.Success == nil {
		return errors.New("invalid DAP response envelope")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	waiter, known := p.pending[message.RequestSeq]
	if !known {
		// A late or duplicate reply must never complete another request.
		return nil
	}
	if message.Command != "" && message.Command != waiter.command {
		return fmt.Errorf("DAP response command does not match request %d", message.RequestSeq)
	}
	delete(p.pending, message.RequestSeq)
	waiter.message = message
	close(waiter.ready)
	return nil
}

func (p *Peer) finish(err error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err == nil {
		p.err = err
		for seq, reply := range p.pending {
			reply.err = err
			close(reply.ready)
			delete(p.pending, seq)
		}
		close(p.done)
	}
	return p.err
}
