package sessionmanager

import (
	"context"
	"errors"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

// OutputScanner is the source composite live-output observer. It does not own
// the manager, PTY, Store or bus and never receives replayed screen captures.
type OutputScanner interface {
	OnOutput(string, string, []byte)
	OnSessionEnd(string)
}
type scannerBinding interface {
	BindSession(string, string, func(context.Context, []byte) error) (func([]byte), func())
}
type boundScanner struct {
	output func([]byte)
	end    func()
}

func (s boundScanner) OnOutput(_, _ string, chunk []byte) { s.output(chunk) }
func (s boundScanner) OnSessionEnd(string)                { s.end() }

type scannerReceiver interface {
	Recv(context.Context) ([]byte, error)
	Close()
}

func consumeScannerOutput(ctx context.Context, id, provider string, scanner OutputScanner, receiver scannerReceiver) {
	defer receiver.Close()
	defer scanner.OnSessionEnd(id)
	for {
		chunk, e := receiver.Recv(ctx)
		if e != nil {
			var lag *pty.LaggedError
			if errors.As(e, &lag) {
				continue
			}
			return
		}
		scanner.OnOutput(id, provider, chunk)
	}
}

// Subscription occurs before the status goroutine is published. The consumer
// borrows the same process-incarnation context, then drains its cancellation
// before the containing observer task can report completion.
func (m *Manager) startOutputScanner(ctx context.Context, row sessionmodel.Session, handle *pty.Handle) func() {
	scanner := m.options.OutputScanner
	if scanner == nil {
		return func() {}
	}
	if binding, ok := scanner.(scannerBinding); ok {
		output, end := binding.BindSession(row.ID, row.Provider, func(call context.Context, data []byte) error {
			return m.inputForGeneration(call, row.ID, data, handle)
		})
		scanner = boundScanner{output: output, end: end}
	}
	receiver := handle.Subscribe()
	lifetime, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); consumeScannerOutput(lifetime, row.ID, row.Provider, scanner, receiver) }()
	return func() { joinScannerOutput(cancel, done) }
}
func (m *Manager) closeOutputScanner() {
	if owner, ok := m.options.OutputScanner.(interface{ Close() }); ok {
		owner.Close()
	}
}

// A natural PTY close drains retained output before OnSessionEnd. Forced owner
// shutdown already cancels the inherited parent context; only then may unread
// frames be abandoned to join the shutdown boundary.
func joinScannerOutput(cancel context.CancelFunc, done <-chan struct{}) { <-done; cancel() }
