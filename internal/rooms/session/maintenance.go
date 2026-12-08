package session

import "time"

// Sweep returns whether state changed and whether the actual manager must
// reclaim driver authority. The host performs that effect before publishing.
func (r *Room) Sweep(now time.Time) (bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sweep(now)
}
func (r *Room) sweep(now time.Time) (bool, bool) {
	changed, reclaim := false, false
	disconnected := []struct {
		id         string
		generation uint64
	}{}
	for id, m := range r.members {
		if m.view.Connected && r.now().Sub(m.heartbeat) >= 10*time.Second {
			disconnected = append(disconnected, struct {
				id         string
				generation uint64
			}{id, m.view.Generation})
		}
	}
	for _, m := range disconnected {
		reclaim = r.disconnect(m.id, m.generation) || reclaim
		changed = true
	}
	expired := []string{}
	for id, m := range r.members {
		if !m.valid(r.now()) || (id != r.host && m.disconnected != nil && r.now().Sub(*m.disconnected) >= Grace && m.view.Admission == Admitted) {
			expired = append(expired, id)
		}
	}
	for _, id := range expired {
		r.withdrawMedia(id)
		delete(r.members, id)
		if r.driver == id {
			r.driver = r.host
			reclaim = true
		}
		changed = true
	}
	for _, m := range r.members {
		if m.presentUntil != nil && m.presentUntil.Before(now) {
			m.view.PresenterAllowed = false
			m.presentUntil = nil
			changed = true
		}
	}
	r.pruneMarks()
	return changed, reclaim
}
func (r *Room) SettleAudio() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.settleAudio() }
func (r *Room) settleAudio() bool {
	if r.audioPendingSince == nil || r.now().Sub(*r.audioPendingSince) < 3*time.Second {
		return false
	}
	active := false
	for _, m := range r.members {
		active = active || m.view.AudioJoined
	}
	r.audioPendingSince = nil
	if !active {
		r.audioEnforcedEpoch = r.audioEpoch
		return false
	}
	for _, m := range r.members {
		m.view.AudioJoined = false
		m.view.Muted = true
	}
	r.audioEpoch++
	r.event(nil, Event{Type: "error", Code: "audio_unavailable", Message: "Room audio stopped because the host did not confirm the audio change"})
	return true
}
func (r *Room) End(reason string) { r.mu.Lock(); defer r.mu.Unlock(); r.end(reason) }
func (r *Room) end(reason string) {
	r.recapInterrupt(reason, true)
	r.ended = true
	clear(r.invites)
	clear(r.members)
	r.presentations = []Presentation{}
	r.grants = []Grant{}
	r.marks = []Annotation{}
	r.messages = []Message{}
	r.event(nil, Event{Type: "ended", Reason: reason})
}
