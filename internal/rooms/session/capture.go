package session

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/pty"
	"otto/internal/rooms/session/recap"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type imageJob struct {
	bytes      []byte
	source     *atomic.Uint64
	generation uint64
}
type captureWrite struct {
	epoch uint64
	event recap.EventData
	image *imageJob
}
type captureState struct {
	room           *Room
	archive        *recap.Archive
	handle         *pty.Handle
	view           recap.Capture
	published      recap.Capture
	consent        *recap.Consent
	control        *recap.Control
	queue          chan captureWrite
	updates        chan struct{}
	queued         atomic.Uint64
	sources        map[string]*atomic.Uint64
	sequences      recap.Sequences
	audioWindows   map[string][]recap.AudioWindow
	started        *time.Time
	terminalCancel context.CancelFunc
	ctx            context.Context
	cancel         context.CancelFunc
	done           chan struct{}
	closeOnce      sync.Once
	tasksMu        sync.Mutex
	tasks          sync.WaitGroup
	closing        bool
	writerDone     chan struct{}
}

// newCaptureQueue owns the real archive writer. The host adds its captured real
// PTY before exposing a capture; queue tests need no fabricated terminal.
// Caller holds room.mu until this capture has been installed on that room.
func newCaptureQueue(room *Room, a *recap.Archive) *captureState {
	ctx, cancel := context.WithCancel(context.Background())
	consent := recap.NewConsent(room.recapRequired())
	view := consent.View()
	view.ID = a.Metadata().ID
	c := &captureState{room: room, archive: a, view: view, published: view, consent: consent, control: recap.NewControl(view), queue: make(chan captureWrite, 128), updates: make(chan struct{}, 1), sources: map[string]*atomic.Uint64{}, sequences: recap.Sequences{}, audioWindows: map[string][]recap.AudioWindow{}, ctx: ctx, cancel: cancel, done: make(chan struct{}), writerDone: make(chan struct{})}
	go c.writer()
	return c
}
func cloneCapture(v recap.Capture) recap.Capture {
	v.ConsentedMemberIDs = append([]string{}, v.ConsentedMemberIDs...)
	if v.Reason != nil {
		s := *v.Reason
		v.Reason = &s
	}
	if v.StartedAt != nil {
		s := *v.StartedAt
		v.StartedAt = &s
	}
	return v
}
func (c *captureState) close() {
	c.closeOnce.Do(func() {
		c.tasksMu.Lock()
		c.closing = true
		c.cancel()
		c.control.Close()
		c.tasksMu.Unlock()
		go func() { c.tasks.Wait(); <-c.writerDone; close(c.done) }()
	})
}
func (r *Room) recapRequired() []string {
	ids := []string{}
	for id, m := range r.members {
		if m.view.Connected && m.view.Admission == Admitted {
			ids = append(ids, id)
		}
	}
	return ids
}
func (c *captureState) publish(reason *string) {
	projection := c.consent.View()
	c.view.State = projection.State
	c.view.Epoch = projection.Epoch
	c.view.ConsentedMemberIDs = projection.ConsentedMemberIDs
	c.view.Reason = reason
	c.archive.SetCapture(c.view.Epoch, c.view.State == recap.Capturing || c.view.State == recap.Finalizing)
	c.control.Publish(c.view)
	c.published = cloneCapture(c.view)
	select {
	case c.updates <- struct{}{}:
	default:
	}
	if c.view.State != recap.Capturing {
		if c.terminalCancel != nil {
			c.terminalCancel()
			c.terminalCancel = nil
		}
		c.started = nil
		c.view.StartedAt = nil
		c.sequences = recap.Sequences{}
		c.audioWindows = map[string][]recap.AudioWindow{}
		if c.view.State != recap.Finalizing {
			c.view.PendingJobs = 0
			for _, token := range c.sources {
				token.Store(0)
			}
			clear(c.sources)
		}
	}
}
func (r *Room) recapInterrupt(reason string, stop bool) {
	c := r.capture
	if c == nil || c.view.State == recap.Stopped {
		return
	}
	c.consent.Interrupt(r.recapRequired(), stop)
	c.publish(&reason)
}
func (c *captureState) enqueue(epoch uint64, event recap.EventData, image []byte) error {
	var imageWork *imageJob
	if image != nil {
		if event.Kind() != "screen" {
			return invalid("Image requires source attribution")
		}
		raw, _ := event.MarshalJSON()
		var source struct {
			ID         string `json:"source_id"`
			Generation uint64 `json:"source_generation"`
		}
		_ = json.Unmarshal(raw, &source)
		token := c.sources[source.ID]
		if token == nil {
			return forbidden("Source expired")
		}
		imageWork = &imageJob{bytes: append([]byte(nil), image...), source: token, generation: source.Generation}
	}
	c.queued.Add(1)
	select {
	case c.queue <- captureWrite{epoch, event, imageWork}:
		return nil
	default:
		c.queued.Add(^uint64(0))
		return conflict("Archive capture queue is full")
	}
}
func (r *Room) recordProcessed(epoch uint64, event recap.EventData) {
	c := r.capture
	if c != nil && c.consent.Processing(epoch) && c.enqueue(epoch, event, nil) != nil {
		r.recapInterrupt("Archive capture queue is full", false)
		r.changed()
	}
}
func (r *Room) record(event recap.EventData) {
	c := r.capture
	if c == nil {
		return
	}
	if event.Kind() == "presentation" {
		raw, _ := event.MarshalJSON()
		var data struct {
			Operation    string       `json:"operation"`
			Presentation Presentation `json:"presentation"`
		}
		_ = json.Unmarshal(raw, &data)
		p := data.Presentation
		for key := range c.sequences {
			if strings.HasPrefix(key, "screen:"+p.ID+":") {
				delete(c.sequences, key)
			}
		}
		if data.Operation == "stop" {
			if token := c.sources[p.ID]; token != nil {
				token.Store(0)
				delete(c.sources, p.ID)
			}
		} else {
			token := c.sources[p.ID]
			if token == nil {
				token = &atomic.Uint64{}
				c.sources[p.ID] = token
			}
			token.Store(p.Generation)
		}
	}
	if c.consent.Accepts(c.view.Epoch) && c.enqueue(c.view.Epoch, event, nil) != nil {
		r.recapInterrupt("Archive capture queue filled; capture paused", false)
		r.changed()
	}
}
func (r *Room) finalizeCapture(id string, epoch uint64) {
	deadline := time.Now().Add(180 * time.Second)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		r.mu.Lock()
		c := r.capture
		if c == nil || c.view.ID != id || c.view.Epoch != epoch || c.view.State != recap.Finalizing {
			r.mu.Unlock()
			return
		}
		drained := c.view.PendingJobs == 0 && c.queued.Load() == 0
		if drained || !time.Now().Before(deadline) {
			reason := "The host finished the recap"
			if !drained {
				reason = "Finalization timed out; unfinished chunks were discarded"
			}
			r.recapInterrupt(reason, true)
			r.changed()
			r.mu.Unlock()
			return
		}
		ctx := c.ctx
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
func (c *captureState) writerFailure(reason string) {
	r := c.room
	r.mu.Lock()
	if r.capture == c {
		r.recapInterrupt(reason, true)
		r.changed()
	}
	r.mu.Unlock()
}
func (c *captureState) transition() error {
	r := c.room
	r.mu.Lock()
	v := cloneCapture(c.published)
	r.mu.Unlock()
	return c.archive.Transition(v)
}
func (c *captureState) writer() {
	defer close(c.writerDone)
	for {
		// Source's biased select gives control transitions priority over queued data.
		select {
		case <-c.updates:
			if c.transition() != nil {
				c.writerFailure("Archive state could not be saved")
				return
			}
			continue
		default:
		}
		select {
		case <-c.ctx.Done():
			_ = c.transition()
			return
		case <-c.updates:
			if c.transition() != nil {
				c.writerFailure("Archive state could not be saved")
				return
			}
		case work := <-c.queue:
			e := c.write(work)
			c.queued.Add(^uint64(0))
			if e != nil {
				c.writerFailure("Archive storage failed or quota reached")
				_ = c.transition()
				return
			}
		}
	}
}
func (c *captureState) write(w captureWrite) error {
	var sourceID string
	if w.event.Kind() == "screen" {
		raw, _ := w.event.MarshalJSON()
		var source struct {
			ID         string `json:"source_id"`
			Generation uint64 `json:"source_generation"`
		}
		_ = json.Unmarshal(raw, &source)
		sourceID = source.ID
		r := c.room
		r.mu.Lock()
		if r.capture != c || !c.consent.Processing(w.epoch) {
			r.mu.Unlock()
			return nil
		}
		valid := false
		for _, p := range r.presentations {
			valid = valid || p.ID == source.ID && p.Generation == source.Generation
		}
		if !valid {
			r.recordProcessed(w.epoch, recap.Gap("screen", nil, &sourceID, "Queued screen sample was invalidated by a source change"))
			r.mu.Unlock()
			return nil
		}
		r.mu.Unlock()
	}
	if w.image == nil {
		return c.archive.Append(w.epoch, w.event)
	}
	image := w.image
	valid := func() bool { return c.archive.Accepts(w.epoch) && image.source.Load() == image.generation }
	id, e := c.archive.PutImage(image.bytes, valid)
	if e != nil {
		return e
	}
	if id == nil {
		return c.archive.Append(w.epoch, recap.Gap("screen", nil, &sourceID, "Screen sample invalidated before storage"))
	}
	raw, _ := w.event.MarshalJSON()
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return e
	}
	object := value.(*orderedjson.Object)
	object.Set("image_id", *id)
	raw, e = orderedjson.Marshal(object)
	if e != nil {
		return e
	}
	var event recap.EventData
	if e = event.UnmarshalJSON(raw); e != nil {
		return e
	}
	appended, e := c.archive.AppendIf(w.epoch, event, valid)
	if e != nil || !appended {
		_ = c.archive.DiscardImage(*id, uint64(len(image.bytes)))
	}
	return e
}

func (r *Room) recordPayload(kind string, fields map[string]any) {
	event, e := recap.Payload(kind, fields)
	if e != nil {
		panic(e)
	}
	r.record(event)
}
func (r *Room) recordPresentation(operation string, p Presentation) {
	r.recordPayload("presentation", map[string]any{"operation": operation, "presentation": p})
}
func (r *Room) recordEvent(e Event) {
	c := r.capture
	if c == nil || !c.consent.Accepts(c.view.Epoch) {
		return
	}
	switch e.Type {
	case "annotation":
		r.recordPayload("annotation", map[string]any{"annotation": e.Annotation})
	case "clear_annotations":
		r.recordPayload("annotations_cleared", map[string]any{"source_id": e.SourceID, "clear_epoch": e.ClearEpoch})
	case "annotation_removed":
		r.recordPayload("annotation_removed", map[string]any{"source_id": e.SourceID, "annotation_id": e.AnnotationID})
	}
}
func (r *Room) recapAudioChanged() {
	c := r.capture
	if c == nil || c.started == nil {
		return
	}
	at := uint64(max(r.now().Sub(*c.started).Milliseconds(), 0))
	for id, m := range r.members {
		windows := c.audioWindows[id]
		audible := m.view.Connected && m.view.AudioJoined && !m.view.Muted && !m.view.RoomMuted
		open := len(windows) > 0 && windows[len(windows)-1].End == nil
		if audible && !open {
			windows = append(windows, recap.AudioWindow{Start: at})
		} else if !audible && open {
			end := at
			windows[len(windows)-1].End = &end
		}
		kept := windows[:0]
		for _, w := range windows {
			if w.End == nil || at-*w.End < 60000 {
				kept = append(kept, w)
			}
		}
		c.audioWindows[id] = kept
	}
}

func (c *captureState) goTask(fn func()) bool {
	c.tasksMu.Lock()
	defer c.tasksMu.Unlock()
	if c.closing {
		return false
	}
	c.tasks.Add(1)
	go func() { defer c.tasks.Done(); fn() }()
	return true
}
func (r *Room) recapAction(actor string, a Action) error {
	if a.Type != "recap_consent" {
		if e := r.requireHost(actor); e != nil {
			return e
		}
	}
	c := r.capture
	if c == nil {
		return conflict("Create a recap through the owner API first")
	}
	switch a.Type {
	case "recap_consent":
		if e := c.consent.Consent(actor, a.Epoch, a.Allow); e != nil {
			return e
		}
		var reason *string
		if !a.Allow {
			s := "A participant withdrew consent"
			reason = &s
		}
		c.publish(reason)
	case "recap_start":
		if c.handle == nil {
			return conflict("The shared process is no longer live")
		}
		if e := c.consent.Start(a.Epoch); e != nil {
			return e
		}
		now := r.now()
		c.started = &now
		stamp, _ := chronotime.FromTime(now)
		text := stamp.RFC3339()
		c.view.StartedAt = &text
		c.publish(nil)
		c.startTerminal()
		r.recapAudioChanged()
		members := []MemberView{}
		for _, m := range r.members {
			if m.view.Admission == Admitted {
				members = append(members, m.view)
			}
		}
		r.recordPayload("participants", map[string]any{"members": members})
		for _, p := range r.presentations {
			r.recordPresentation("current", p)
		}
	case "recap_pause":
		c.consent.Interrupt(r.recapRequired(), false)
		s := "The host paused capture; unfinished processing was discarded"
		c.publish(&s)
	case "recap_stop":
		if c.view.State == recap.Stopped || c.view.State == recap.Finalizing {
			return nil
		}
		c.consent.Finalize()
		s := "Finishing accepted transcript and screen samples"
		c.publish(&s)
		id, epoch := c.view.ID, c.view.Epoch
		c.goTask(func() { r.finalizeCapture(id, epoch) })
	}
	return nil
}
func (c *captureState) startTerminal() {
	output := c.handle.Subscribe()
	ctx, cancel := context.WithCancel(c.ctx)
	c.terminalCancel = cancel
	epoch, id := c.view.Epoch, c.view.ID
	if !c.goTask(func() {
		defer output.Close()
		for {
			b, e := output.Recv(ctx)
			if e != nil {
				var lag *pty.LaggedError
				if errors.As(e, &lag) {
					r := c.room
					r.mu.Lock()
					if r.capture == c && c.view.ID == id {
						r.recapInterrupt("Terminal capture fell behind; capture paused", false)
						r.changed()
					}
					r.mu.Unlock()
				}
				return
			}
			r := c.room
			r.mu.Lock()
			if r.capture != c || c.view.ID != id || !c.consent.Accepts(epoch) {
				r.mu.Unlock()
				return
			}
			r.record(recap.Terminal(base64.StdEncoding.EncodeToString(b)))
			r.mu.Unlock()
		}
	}) {
		output.Close()
		cancel()
	}
}
