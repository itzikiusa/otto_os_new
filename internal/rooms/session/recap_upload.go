package session

import (
	"context"
	"math"
	"otto/internal/core"
	"otto/internal/rooms/session/engines"
	"otto/internal/rooms/session/recap"
	"otto/internal/sourcebase64"
	"strconv"
)

type RecapAudioRequest struct {
	CaptureEpoch     uint64 `json:"capture_epoch"`
	MemberID         string `json:"member_id"`
	MemberGeneration uint64 `json:"member_generation"`
	Sequence         uint64 `json:"sequence"`
	OffsetMS         uint64 `json:"offset_ms"`
	DurationMS       uint64 `json:"duration_ms"`
	WAVBase64        string `json:"wav_base64"`
}
type RecapScreenRequest struct {
	CaptureEpoch     uint64 `json:"capture_epoch"`
	SourceID         string `json:"source_id"`
	SourceGeneration uint64 `json:"source_generation"`
	Sequence         uint64 `json:"sequence"`
	OffsetMS         uint64 `json:"offset_ms"`
	JPEGBase64       string `json:"jpeg_base64"`
}
type RecapGapRequest struct {
	CaptureEpoch uint64  `json:"capture_epoch"`
	Kind         string  `json:"kind"`
	MemberID     *string `json:"member_id"`
	SourceID     *string `json:"source_id"`
	Reason       string  `json:"reason"`
}

func (s *Service) captureRoom(owner, id string) (*Room, *recap.Store, error) {
	disk, e := s.archiveStore()
	if e != nil {
		return nil, nil, e
	}
	a, e := disk.Get(id, owner)
	if e != nil {
		return nil, nil, e
	}
	room, e := s.registry.Get(a.Metadata().RoomID)
	if e != nil {
		return nil, nil, e
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	if e = room.live(); e != nil {
		return nil, nil, e
	}
	host := room.members[room.host]
	if host == nil || !host.view.Connected || room.capture == nil || room.capture.view.ID != id {
		return nil, nil, forbidden("Recap capture is no longer connected")
	}
	return room, disk, nil
}
func (c *captureState) active(epoch, offset uint64) error {
	if !c.consent.Accepts(epoch) {
		return forbidden("Capture consent epoch expired")
	}
	if c.started == nil || offset > uint64(max(c.room.now().Sub(*c.started).Milliseconds(), 0))+5000 {
		return invalid("Media offset is outside the current capture interval")
	}
	return nil
}
func (c *captureState) beginJob() func() {
	c.view.PendingJobs++
	id, epoch := c.view.ID, c.view.Epoch
	return func() {
		r := c.room
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.capture == c && c.view.ID == id && c.view.Epoch == epoch {
			if c.view.PendingJobs > 0 {
				c.view.PendingJobs--
			}
			r.changed()
		}
	}
}
func processingPermit(ctx context.Context, disk *recap.Store) (func(), error) {
	select {
	case disk.Inference <- struct{}{}:
		return func() { <-disk.Inference }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *Service) RecapAudio(parent context.Context, owner, id string, req RecapAudioRequest) error {
	ctx, release, e := s.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	room, disk, e := s.captureRoom(owner, id)
	if e != nil {
		return e
	}
	bytes, e := sourcebase64.DecodeStandard(req.WAVBase64)
	if e != nil {
		return invalid("Invalid base64 WAV")
	}
	if e = recap.ValidateAudio(bytes, req.DurationMS); e != nil {
		return e
	}
	select {
	case disk.Queued <- struct{}{}:
	default:
		return conflict("Local processing is busy; retry shortly")
	}
	transferred := false
	defer func() {
		if !transferred {
			<-disk.Queued
		}
	}()
	cfg, e := s.recapSettings(ctx)
	if e != nil {
		return e
	}
	room.mu.Lock()
	m, e := room.admitted(req.MemberID)
	if e != nil {
		room.mu.Unlock()
		return e
	}
	if !m.view.Connected || m.view.Generation != req.MemberGeneration {
		room.mu.Unlock()
		return forbidden("Participant audio is not shared")
	}
	name := m.view.Name
	c := room.capture
	if c == nil {
		room.mu.Unlock()
		return invalid("Recap ended")
	}
	if c.view.ID != id {
		room.mu.Unlock()
		return forbidden("Recap was replaced")
	}
	if req.OffsetMS > math.MaxUint64-req.DurationMS {
		room.mu.Unlock()
		return invalid("Audio offset overflow")
	}
	end := req.OffsetMS + req.DurationMS
	if e = c.active(req.CaptureEpoch, end); e != nil {
		room.mu.Unlock()
		return e
	}
	if !recap.AudioInterval(c.audioWindows[req.MemberID], req.OffsetMS, end) {
		room.mu.Unlock()
		return forbidden("Audio chunk falls outside a shared audible interval")
	}
	if e = c.sequences.Accept("audio:"+req.MemberID, req.Sequence, req.OffsetMS, false); e != nil {
		room.mu.Unlock()
		return e
	}
	payload, e := recap.Payload("audio_pending", map[string]any{"member_id": req.MemberID, "member_name": name, "sequence": req.Sequence, "offset_ms": req.OffsetMS, "duration_ms": req.DurationMS})
	if e != nil {
		room.mu.Unlock()
		return e
	}
	if e = c.enqueue(req.CaptureEpoch, payload, nil); e != nil {
		room.mu.Unlock()
		return e
	}
	finished := c.beginJob()
	room.changed()
	accepted := c.goTask(func() {
		defer func() { <-disk.Queued }()
		defer finished()
		jobctx, cancel, ok := c.control.WhileConsented(c.ctx, req.CaptureEpoch)
		if !ok {
			return
		}
		defer cancel()
		permit, e := processingPermit(jobctx, disk)
		if e != nil {
			return
		}
		segments, e := engines.Transcribe(jobctx, cfg, bytes)
		permit()
		if jobctx.Err() != nil {
			return
		}
		room.mu.Lock()
		defer room.mu.Unlock()
		current := room.members[req.MemberID]
		if room.capture != c || !c.consent.Processing(req.CaptureEpoch) || current == nil || !current.view.Connected || current.view.Generation != req.MemberGeneration {
			return
		}
		var payload recap.EventData
		if e != nil {
			member := req.MemberID
			payload = recap.Gap("speech", &member, nil, e.Error())
		} else {
			payload, e = recap.Payload("speech", map[string]any{"member_id": req.MemberID, "member_name": name, "sequence": req.Sequence, "offset_ms": req.OffsetMS, "segments": segments})
			if e != nil {
				panic(e)
			}
		}
		room.recordProcessed(req.CaptureEpoch, payload)
	})
	room.mu.Unlock()
	if !accepted {
		finished()
		return conflict("Session rooms closed")
	}
	transferred = true
	return nil
}
func (s *Service) RecapScreen(parent context.Context, owner, id string, req RecapScreenRequest) error {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	room, disk, e := s.captureRoom(owner, id)
	if e != nil {
		return e
	}
	bytes, e := sourcebase64.DecodeStandard(req.JPEGBase64)
	if e != nil {
		return invalid("Invalid base64 JPEG")
	}
	if _, _, e = engines.JPEGDimensions(bytes); e != nil {
		return e
	}
	select {
	case disk.Queued <- struct{}{}:
	default:
		return conflict("Local processing is busy; retry shortly")
	}
	transferred := false
	defer func() {
		if !transferred {
			<-disk.Queued
		}
	}()
	room.mu.Lock()
	title := ""
	found := false
	for _, p := range room.presentations {
		if p.ID == req.SourceID && p.Generation == req.SourceGeneration {
			title = p.Title
			found = true
			break
		}
	}
	if !found {
		room.mu.Unlock()
		return forbidden("Source generation expired")
	}
	c := room.capture
	if c == nil {
		room.mu.Unlock()
		return invalid("Recap ended")
	}
	if c.view.ID != id {
		room.mu.Unlock()
		return forbidden("Recap was replaced")
	}
	if e = c.active(req.CaptureEpoch, req.OffsetMS); e != nil {
		room.mu.Unlock()
		return e
	}
	if e = c.sequences.Accept("screen:"+req.SourceID+":"+strconv.FormatUint(req.SourceGeneration, 10), req.Sequence, req.OffsetMS, true); e != nil {
		room.mu.Unlock()
		return e
	}
	finished := c.beginJob()
	room.changed()
	accepted := c.goTask(func() {
		defer func() { <-disk.Queued }()
		defer finished()
		jobctx, cancel, ok := c.control.WhileConsented(c.ctx, req.CaptureEpoch)
		if !ok {
			return
		}
		defer cancel()
		permit, e := processingPermit(jobctx, disk)
		if e != nil {
			return
		}
		room.mu.Lock()
		valid := false
		for _, p := range room.presentations {
			valid = valid || p.ID == req.SourceID && p.Generation == req.SourceGeneration
		}
		room.mu.Unlock()
		var text string
		if !valid {
			e = forbidden("Screen source changed before recognition")
		} else if s.ocrExecutable == "" {
			e = core.Error{Kind: core.Internal, Detail: "Room OCR helper executable is unavailable"}
		} else {
			text, e = engines.RecognizeScreen(jobctx, s.ocrExecutable, bytes)
		}
		permit()
		if jobctx.Err() != nil {
			return
		}
		room.mu.Lock()
		defer room.mu.Unlock()
		if room.capture != c || !c.consent.Processing(req.CaptureEpoch) {
			return
		}
		valid = false
		for _, p := range room.presentations {
			valid = valid || p.ID == req.SourceID && p.Generation == req.SourceGeneration
		}
		if !valid {
			source := req.SourceID
			room.recordProcessed(req.CaptureEpoch, recap.Gap("screen", nil, &source, "Screen sample processing was invalidated by a source change"))
			return
		}
		var reason *string
		if e != nil {
			s := e.Error()
			reason = &s
			text = ""
		}
		payload, e := recap.Payload("screen", map[string]any{"source_id": req.SourceID, "source_generation": req.SourceGeneration, "title": title, "image_id": "", "offset_ms": req.OffsetMS, "text": text})
		if e != nil {
			panic(e)
		}
		if e = c.enqueue(req.CaptureEpoch, payload, bytes); e != nil {
			room.recapInterrupt("Archive capture queue is full", false)
			room.changed()
		}
		if reason != nil {
			source := req.SourceID
			room.recordProcessed(req.CaptureEpoch, recap.Gap("screen_text", nil, &source, *reason))
		}
	})
	room.mu.Unlock()
	if !accepted {
		finished()
		return conflict("Session rooms closed")
	}
	transferred = true
	return nil
}
func (s *Service) RecapGap(parent context.Context, owner, id string, req RecapGapRequest) error {
	_, release, e := s.admitOperation(parent)
	if e != nil {
		return e
	}
	defer release()
	if req.Kind == "" || len(req.Kind) > 64 || req.Reason == "" || len(req.Reason) > 1024 {
		return invalid("Gap kind/reason is empty or too long")
	}
	room, _, e := s.captureRoom(owner, id)
	if e != nil {
		return e
	}
	room.mu.Lock()
	defer room.mu.Unlock()
	c := room.capture
	if c == nil {
		return invalid("Recap ended")
	}
	if c.view.ID != id {
		return forbidden("Recap was replaced")
	}
	if e = c.active(req.CaptureEpoch, 0); e != nil {
		return e
	}
	if req.MemberID != nil {
		if _, e = room.admitted(*req.MemberID); e != nil {
			return e
		}
	}
	if req.SourceID != nil {
		found := false
		for _, p := range room.presentations {
			found = found || p.ID == *req.SourceID
		}
		if !found {
			return invalid("Source no longer exists")
		}
	}
	room.recordProcessed(req.CaptureEpoch, recap.Gap(req.Kind, req.MemberID, req.SourceID, req.Reason))
	return nil
}
