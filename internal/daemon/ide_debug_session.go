package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"otto/internal/core"
	"otto/internal/idedap"
)

const (
	localDebugHandshakeBudget  = 25 * time.Second
	localDebugDisconnectBudget = 2 * time.Second
	localDebugOutputLimit      = 96
)

type localDebugSession struct {
	id, owner string
	life      context.Context
	cancel    context.CancelFunc
	stopping  chan struct{}
	done      chan struct{}

	mu                        sync.Mutex
	changed                   chan struct{}
	snapshot                  localDebugSnapshot
	lease                     *localDelveLaunch
	peer                      *idedap.Peer
	startupCancel             context.CancelFunc
	stopTimer                 *time.Timer
	stopRequested             bool
	stopCause                 error
	retiring                  bool
	configured                bool
	exited                    bool
	cleanup, debuggeeUnproved error

	tasks                  sync.WaitGroup
	queuedStop             *idedap.Message
	stopContext            context.Context
	stopCancel             context.CancelFunc
	references             map[int64]bool
	variablesCancel        context.CancelFunc
	watchReads             int
	frameIDs               map[int64]int64
	nextFrameID            int64
	frameSelectionInFlight context.Context
	breakpointEditInFlight bool
	resumeContext          context.Context
	pauseContext           context.Context
}

func (s *localDebugSession) requestStop(cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requestStopLocked(cause)
}

func (s *localDebugSession) requestStopLocked(cause error) {
	if s.stopRequested || s.retiring || debugTerminal(s.snapshot.State) {
		return
	}
	s.stopRequested, s.stopCause = true, cause
	s.cancelStopLocked()
	close(s.stopping)
	if s.startupCancel != nil {
		s.startupCancel()
	}
	if s.peer == nil {
		s.cancel() // No DAP launch was possible.
	} else {
		// Fence a stalled protocol write without tying cleanup to an HTTP waiter.
		s.stopTimer = time.AfterFunc(2*localDebugDisconnectBudget, s.cancel)
	}
}

func (s *localDebugSession) waitDone(wait context.Context) (localDebugSnapshot, error) {
	select {
	case <-wait.Done():
		return localDebugSnapshot{}, wait.Err()
	case <-s.done:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot, errors.Join(s.cleanup, s.debuggeeUnproved)
}

func (s *localDebugSession) reaped() bool {
	select {
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.cleanup == nil && s.debuggeeUnproved == nil
	default:
		return false
	}
}

func (s *localDebugSession) run(parent context.Context, plan idedap.DelveLaunchPlan, check func(context.Context) error, prepare func() (*localDelveLaunch, error)) {
	defer close(s.done)
	stopParent := context.AfterFunc(parent, func() { s.requestStop(nil) })
	defer stopParent()
	defer s.cancel()

	lease, err := prepare()
	if err != nil {
		s.finish(err, nil, nil)
		return
	}
	s.mu.Lock()
	s.lease = lease
	s.mu.Unlock()
	proof := make(chan error, 1)
	context.AfterFunc(s.life, func() { proof <- lease.Close(context.Background()) })

	transport, err := lease.Start(s.life)
	if err == nil {
		err = check(s.life)
	}
	if err != nil {
		s.cancel()
		s.finish(err, <-proof, nil)
		return
	}
	peer := idedap.NewPeer(transport.FromWorker, transport.ToWorker)
	s.mu.Lock()
	if s.stopRequested {
		s.mu.Unlock()
		s.cancel()
		s.finish(nil, <-proof, nil)
		return
	}
	start, cancelStart := context.WithCancel(s.life)
	s.peer, s.startupCancel = peer, cancelStart
	s.mu.Unlock()

	serveDone := make(chan error, 1)
	diagDone := make(chan struct{})
	go func() { serveDone <- peer.Serve(s.life) }()
	go func() { defer close(diagDone); s.readDiagnostics(transport.Diagnostics) }()
	budget := time.AfterFunc(localDebugHandshakeBudget, func() { s.requestStop(context.DeadlineExceeded) })
	plan.BuiltGoDirectory = lease.goBuildDirectory
	result, err := peer.StartLocalDelve(start, plan, s.notice)
	budget.Stop()
	cancelStart()
	s.mu.Lock()
	s.startupCancel = nil
	if err == nil && !s.stopRequested && !s.exited {
		s.configured = true
		s.applyStartupLocked(result)
		if s.snapshot.State == "starting" {
			s.snapshot.State = "running"
		}
		if s.queuedStop != nil {
			s.inspectLocked(*s.queuedStop)
			s.queuedStop = nil
		}
		s.publishLocked(true)
	}
	s.mu.Unlock()

	if err == nil {
		err = s.serveNotices(peer)
	}
	s.mu.Lock()
	s.retiring = true
	s.cancelStopLocked()
	s.mu.Unlock()
	disconnectErr := s.disconnect(peer)
	s.cancel()
	cleanup := <-proof
	serveErr := <-serveDone
	<-diagDone
	s.tasks.Wait()
	s.mu.Lock()
	exited, stopping := s.exited, s.stopRequested
	s.mu.Unlock()
	// Delve's native backend can place the debuggee in its own process
	// group. The worker-group cleanup alone cannot prove that target gone.
	var uncertain error
	if disconnectErr != nil && !exited {
		uncertain = errors.Join(errors.New("Delve debuggee termination is unproved"), disconnectErr)
	}
	if err == nil && !exited && !stopping {
		err = serveErr
	}
	s.finish(err, cleanup, uncertain)
}

func (s *localDebugSession) serveNotices(peer *idedap.Peer) error {
	for {
		s.mu.Lock()
		exited := s.exited
		s.mu.Unlock()
		if exited {
			return nil
		}
		select {
		case <-s.stopping:
			return nil
		case <-s.life.Done():
			return s.life.Err()
		case notice, ok := <-peer.Notices():
			if !ok {
				return io.ErrUnexpectedEOF
			}
			if notice.Type == "request" {
				if err := peer.RejectReverse(s.life, notice); err != nil {
					return err
				}
			} else {
				s.notice(notice)
			}
		}
	}
}

func (s *localDebugSession) disconnect(peer *idedap.Peer) error {
	ctx, cancel := context.WithTimeout(s.life, localDebugDisconnectBudget)
	defer cancel()
	// Only the owned worker lifetime can unblock a raw pipe Send.
	stopIO := context.AfterFunc(ctx, s.cancel)
	defer stopIO()
	result := make(chan error, 1)
	go func() {
		reply, err := peer.Send(ctx, "disconnect", map[string]bool{"terminateDebuggee": true})
		if err == nil {
			var response idedap.Message
			response, err = reply.Await(ctx)
			if err == nil && (response.Success == nil || !*response.Success) {
				err = errors.New("Delve refused disconnect")
			}
		}
		result <- err
	}()
	notices := peer.Notices()
	for {
		select {
		case err := <-result:
			return err
		case <-ctx.Done():
			s.cancel()
			return <-result
		case notice, open := <-notices:
			if !open {
				notices = nil
				continue
			}
			if notice.Type == "event" {
				s.notice(notice)
			}
		}
	}
}

func (s *localDebugSession) finish(protocol, cleanup, uncertain error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retiring = true
	s.clearStopLocked()
	if s.stopTimer != nil {
		s.stopTimer.Stop()
	}
	s.cleanup, s.debuggeeUnproved = cleanup, uncertain
	if s.stopRequested && (protocol == nil || errors.Is(protocol, context.Canceled) || errors.Is(protocol, io.ErrClosedPipe)) {
		protocol = s.stopCause
	}
	if s.exited && errors.Is(protocol, io.ErrUnexpectedEOF) {
		protocol = nil
	}
	// Keep the protocol cause as the user-visible error when retirement
	// separately failed. The retained owner still returns cleanup failures.
	if protocol == nil {
		protocol = errors.Join(cleanup, uncertain)
	}
	s.snapshot.State = "terminated"
	if protocol != nil {
		s.snapshot.State = "error"
		message := protocol.Error()
		s.snapshot.Error = &message
	}
	s.publishLocked(true)
}

func (s *localDebugSession) publishLocked(state bool) {
	s.snapshot.Revision++
	if state {
		s.snapshot.StateVersion++
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

func emptyDebugStop(generation uint32) idedap.Stop {
	return idedap.Stop{StopSeq: generation, Threads: []idedap.Thread{}, StackFrames: []idedap.Frame{}, Scopes: []idedap.Scope{}}
}

func (s *localDebugSession) cancelStopLocked() {
	if s.stopCancel != nil {
		s.stopCancel()
	}
	s.stopCancel, s.stopContext, s.references, s.queuedStop = nil, nil, nil, nil
	s.frameIDs = nil
}

func (s *localDebugSession) clearStopLocked() {
	s.cancelStopLocked()
	s.snapshot.Stop = emptyDebugStop(s.snapshot.StopSeq)
}

func (s *localDebugSession) notice(event idedap.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event.Event == "exited" || event.Event == "terminated" {
		s.exited = true
		s.cancelStopLocked()
		return
	}
	if debugTerminal(s.snapshot.State) {
		return
	}
	if event.Event == "output" {
		var output struct {
			Category string
			Output   string
		}
		if json.Unmarshal(event.Body, &output) == nil {
			s.outputLocked(output.Category, output.Output)
		}
		return
	}
	if s.stopRequested || s.retiring || s.exited {
		return
	}
	switch event.Event {
	case "stopped":
		s.clearStopLocked()
		s.snapshot.StopSeq++
		s.snapshot.State = "paused"
		if s.configured {
			s.inspectLocked(event)
		} else {
			s.queuedStop = &event
		}
		s.publishLocked(true)
	case "continued":
		if s.resumeContext != nil || s.snapshot.State == "running" {
			// Delve sends continued before its next reply. The pending
			// command's acknowledgment owns this paused transition.
			return
		}
		s.clearStopLocked()
		if s.configured {
			s.snapshot.State = "running"
		}
		s.publishLocked(true)
	}
}

func (s *localDebugSession) inspectLocked(event idedap.Message) {
	ctx, cancel := context.WithCancel(s.life)
	s.stopContext, s.stopCancel = ctx, cancel
	seq := s.snapshot.StopSeq
	s.tasks.Go(func() {
		stop, err := s.peer.InspectStop(ctx, event, seq)
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil || ctx.Err() != nil || s.snapshot.State != "paused" || s.snapshot.StopSeq != seq {
			return
		}
		s.assignFrameIDsLocked(&stop)
		s.publishStopProjectionLocked(stop)
	})
}

func (s *localDebugSession) publishStopProjectionLocked(stop idedap.Stop) {
	if s.variablesCancel != nil {
		s.variablesCancel()
	}
	s.references = make(map[int64]bool)
	for _, scope := range stop.Scopes {
		if scope.VariablesReference > 0 {
			s.references[scope.VariablesReference] = true
		}
	}
	s.snapshot.Stop = stop
	s.publishLocked(true)
}

func (s *localDebugSession) variables(wait context.Context, reference int64) ([]idedap.Variable, error) {
	if err := wait.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if !s.configured || s.stopContext == nil || s.snapshot.State != "paused" || !s.references[reference] ||
		s.stopRequested || s.retiring || s.variablesCancel != nil {
		s.mu.Unlock()
		return nil, core.Error{Kind: core.Conflict, Detail: "variable reference is unavailable for the current stop"}
	}
	ctx, cancel := context.WithCancel(s.stopContext)
	s.variablesCancel = cancel
	stopWaiter := context.AfterFunc(wait, cancel)
	seq := s.snapshot.StopSeq
	type result struct {
		values []idedap.Variable
		err    error
	}
	done := make(chan result, 1)
	s.tasks.Go(func() {
		defer cancel()
		defer stopWaiter()
		values, err := s.peer.Variables(ctx, reference)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.variablesCancel = nil
		if ctx.Err() != nil || s.snapshot.State != "paused" || s.snapshot.StopSeq != seq {
			done <- result{err: core.Error{Kind: core.Conflict, Detail: "stop or frame changed while reading variables"}}
			return
		}
		if err == nil {
			for _, item := range values {
				if item.VariablesReference > 0 {
					s.references[item.VariablesReference] = true
				}
			}
		}
		done <- result{values, err}
	})
	s.mu.Unlock()
	select {
	case <-wait.Done():
		return nil, wait.Err()
	case got := <-done:
		return got.values, got.err
	}
}

func (s *localDebugSession) outputLocked(category, text string) {
	if text == "" {
		return
	}
	category, text = normalizeDebugOutput(category, text)
	s.snapshot.OutputSeq++
	existing := s.snapshot.Output
	if len(existing) == localDebugOutputLimit {
		existing = existing[1:]
	}
	next := make([]localDebugOutput, len(existing), len(existing)+1)
	copy(next, existing)
	s.snapshot.Output = append(next, localDebugOutput{category, text, s.snapshot.OutputSeq})
	s.publishLocked(false)
}

func (s *localDebugSession) readDiagnostics(reader *bufio.Reader) {
	lines := bufio.NewScanner(reader)
	lines.Buffer(make([]byte, 4096), localDelveDiagnosticSize)
	for lines.Scan() {
		category, line, ok := strings.Cut(lines.Text(), "\t")
		if ok && (category == "stdout" || category == "stderr") {
			s.mu.Lock()
			s.outputLocked(category, line+"\n")
			s.mu.Unlock()
		}
	}
}

func (s *localDebugSession) applyStartupLocked(got idedap.DelveStartupResult) {
	breakpoints := append([]localDebugBreakpoint{}, s.snapshot.Breakpoints...)
	for _, source := range got.Breakpoints {
		var body struct {
			Breakpoints []struct {
				Verified *bool
				Message  *string
			}
		}
		_ = json.Unmarshal(source.Response.Body, &body)
		index := 0
		for i := range breakpoints {
			bp := &breakpoints[i]
			if bp.Path != source.Path || !*bp.Enabled {
				continue
			}
			if source.Response.Success != nil && *source.Response.Success && index < len(body.Breakpoints) {
				bp.Verified, bp.Message = body.Breakpoints[index].Verified, body.Breakpoints[index].Message
			} else {
				bp.Verified = new(bool)
				message := source.Response.Error
				if message != "" {
					bp.Message = &message
				}
			}
			index++
		}
	}
	s.snapshot.Breakpoints = breakpoints
}
