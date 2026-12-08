package session

import (
	"math"
	"otto/internal/chronotime"
	"slices"
	"time"

	"github.com/google/uuid"
)

func (r *Room) annotationAction(actor string, a Action) error {
	if a.Type == "annotations_enabled" {
		if err := r.requireHost(actor); err != nil {
			return err
		}
		r.annotationsEnabled = a.Enabled
		for i := range r.grants {
			g := &r.grants[i]
			g.Allowed = false
			g.Requested = false
			g.Epoch++
		}
		r.marks = []Annotation{}
		for i := range r.presentations {
			r.presentations[i].ClearEpoch++
		}
		if a.Enabled {
			for i := range r.grants {
				g := &r.grants[i]
				if !g.Blocked && slices.ContainsFunc(r.presentations, func(p Presentation) bool { return p.ID == g.SourceID && p.MemberID == g.MemberID }) {
					g.Allowed = true
				}
			}
		}
		return nil
	}
	index := slices.IndexFunc(r.presentations, func(p Presentation) bool { return p.ID == a.SourceID })
	if index < 0 {
		return invalid("Presentation no longer exists")
	}
	source := r.presentations[index]
	switch a.Type {
	case "request_annotation":
		if !r.annotationsEnabled {
			return forbidden("Room annotations are disabled")
		}
		i := slices.IndexFunc(r.grants, func(g Grant) bool { return g.SourceID == a.SourceID && g.MemberID == actor })
		if i >= 0 {
			if r.grants[i].Blocked {
				return forbidden("The host revoked this annotation permission")
			}
			r.grants[i].Requested = true
		} else {
			r.grants = append(r.grants, Grant{SourceID: a.SourceID, MemberID: actor, Requested: true, Epoch: 1})
		}
	case "grant_annotation":
		if source.MemberID != actor {
			return forbidden("Only the presenter can approve annotations")
		}
		if _, err := r.admitted(a.MemberID); err != nil {
			return err
		}
		if !r.annotationsEnabled {
			return forbidden("Room annotations are disabled")
		}
		i := slices.IndexFunc(r.grants, func(g Grant) bool { return g.SourceID == a.SourceID && g.MemberID == a.MemberID })
		if i < 0 {
			return invalid("No annotation request")
		}
		g := &r.grants[i]
		if g.Blocked {
			return forbidden("The host revoked this annotation permission")
		}
		g.Allowed = a.Allowed
		g.Requested = false
		g.Epoch++
		r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.SourceID == a.SourceID && m.MemberID == a.MemberID })
	case "revoke_annotation":
		if err := r.requireHost(actor); err != nil {
			return err
		}
		if _, err := r.admitted(a.MemberID); err != nil {
			return err
		}
		i := slices.IndexFunc(r.grants, func(g Grant) bool { return g.SourceID == a.SourceID && g.MemberID == a.MemberID })
		if i >= 0 {
			g := &r.grants[i]
			g.Allowed = false
			g.Requested = false
			g.Blocked = a.Blocked
			g.Epoch++
		} else {
			r.grants = append(r.grants, Grant{SourceID: a.SourceID, MemberID: a.MemberID, Blocked: a.Blocked, Epoch: 1})
		}
		r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.SourceID == a.SourceID && m.MemberID == a.MemberID })
	case "annotation":
		if !r.annotationsEnabled || source.Generation != a.SourceGeneration || source.ClearEpoch != a.ClearEpoch {
			return forbidden("Annotation source or clear epoch expired")
		}
		if !slices.ContainsFunc(r.grants, func(g Grant) bool {
			return g.SourceID == a.SourceID && g.MemberID == actor && g.Allowed && !g.Blocked && g.Epoch == a.GrantEpoch
		}) {
			return forbidden("Annotation grant expired")
		}
		if len(a.Points) == 0 || len(a.Points) > 64 || slices.ContainsFunc(a.Points, func(p Point) bool {
			return math.IsNaN(p.X) || math.IsNaN(p.Y) || math.IsInf(p.X, 0) || math.IsInf(p.Y, 0) || p.X < 0 || p.X > 1 || p.Y < 0 || p.Y > 1
		}) {
			return invalid("Annotations require 1–64 normalized points")
		}
		if a.Tool == Pointer && len(a.Points) != 1 {
			return invalid("Pointer requires one point")
		}
		if a.Tool == Highlight && len(a.Points) != 2 {
			return invalid("Highlight requires two corners")
		}
		m := r.members[actor]
		if err := m.annotationRate.TakeAt(r.now(), 32, 48, RateLimited); err != nil {
			return err
		}
		if a.Tool == Pointer {
			if m.pointerAt != nil && r.now().Sub(*m.pointerAt) < 50*time.Millisecond {
				return invalid("Pointer updates are limited to 20 per second")
			}
			now := r.now()
			m.pointerAt = &now
			r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.SourceID == a.SourceID && m.MemberID == actor && m.Tool == Pointer })
		}
		r.pruneMarks()
		n := 0
		for _, m := range r.marks {
			if m.SourceID == a.SourceID {
				n++
			}
		}
		if n >= 128 {
			return invalid("Too many live annotations on this source")
		}
		ttl := 10 * time.Second
		if a.Tool == Pointer {
			ttl = time.Second
		}
		expiry, _ := chronotime.FromTime(r.now().Add(ttl))
		mark := Annotation{ID: uuid.NewString(), SourceID: a.SourceID, SourceGeneration: a.SourceGeneration, ClearEpoch: a.ClearEpoch, GrantEpoch: a.GrantEpoch, MemberID: actor, Tool: a.Tool, Points: slices.Clone(a.Points), ExpiresAt: expiry.RFC3339()}
		r.marks = append(r.marks, mark)
		r.event(nil, Event{Type: "annotation", Annotation: &mark})
	case "clear_annotations":
		if actor != r.host && actor != source.MemberID {
			return forbidden("Only presenter or host can clear this source")
		}
		r.presentations[index].ClearEpoch++
		epoch := r.presentations[index].ClearEpoch
		r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.SourceID == a.SourceID })
		r.event(nil, Event{Type: "clear_annotations", SourceID: a.SourceID, ClearEpoch: epoch})
	case "undo_annotation":
		for i := len(r.marks) - 1; i >= 0; i-- {
			m := r.marks[i]
			if m.SourceID == a.SourceID && m.MemberID == actor {
				r.marks = slices.Delete(r.marks, i, i+1)
				r.event(nil, Event{Type: "annotation_removed", SourceID: a.SourceID, AnnotationID: m.ID})
				break
			}
		}
	default:
		return invalid("Invalid annotation action")
	}
	return nil
}
func (r *Room) pruneMarks() {
	now, _ := chronotime.FromTime(r.now())
	r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool {
		expiry, err := chronotime.ParseRFC3339(m.ExpiresAt)
		return err != nil || !expiry.After(now)
	})
}
