package session

import (
	"slices"
	"time"

	"github.com/google/uuid"
)

func (r *Room) presentationAction(actor string, a Action) error {
	switch a.Type {
	case "request_present":
		r.members[actor].view.PresenterRequested = true
	case "grant_present":
		if err := r.requireHost(actor); err != nil {
			return err
		}
		m, err := r.admitted(a.MemberID)
		if err != nil {
			return err
		}
		if !m.view.Connected {
			return forbidden("Presenter is disconnected")
		}
		if !a.Allowed {
			sources := []string{}
			for _, p := range r.presentations {
				if p.MemberID == a.MemberID {
					sources = append(sources, p.ID)
				}
			}
			for _, source := range sources {
				r.stopSource(source)
			}
		}
		m.view.PresenterAllowed = a.Allowed
		m.view.PresenterRequested = false
		m.presentUntil = nil
		if a.Allowed {
			until := r.now().Add(time.Minute)
			m.presentUntil = &until
		}
	case "start_present":
		m, err := r.member(actor)
		if err != nil {
			return err
		}
		if actor != r.host && (!m.view.PresenterAllowed || m.presentUntil != nil && m.presentUntil.Before(r.now())) {
			return forbidden("Request permission to present")
		}
		if len(r.presentations) >= 4 || slices.ContainsFunc(r.presentations, func(p Presentation) bool { return p.MemberID == actor }) {
			return conflict("One source per participant is supported")
		}
		if trim(a.Title) == "" || len(a.Title) > 200 || a.Width == 0 || a.Height == 0 || a.Width > 16384 || a.Height > 16384 {
			return invalid("Invalid presentation title or dimensions")
		}
		id := uuid.NewString()
		r.presentations = append(r.presentations, Presentation{ID: id, MemberID: actor, Generation: 1, Title: a.Title, Width: a.Width, Height: a.Height})
		r.grants = append(r.grants, Grant{SourceID: id, MemberID: actor, Allowed: r.annotationsEnabled, Epoch: 1})
		m.presentUntil = nil
		r.recordPresentation("start", r.presentations[len(r.presentations)-1])
	case "update_present":
		index := slices.IndexFunc(r.presentations, func(p Presentation) bool { return p.ID == a.SourceID })
		if index < 0 {
			return invalid("Presentation no longer exists")
		}
		source := &r.presentations[index]
		if source.MemberID != actor {
			return forbidden("Only the presenter can update source geometry")
		}
		if a.Width == 0 || a.Height == 0 || a.Width > 16384 || a.Height > 16384 {
			return invalid("Invalid presentation dimensions")
		}
		if source.Width == a.Width && source.Height == a.Height {
			return nil
		}
		source.Width = a.Width
		source.Height = a.Height
		source.Generation++
		source.ClearEpoch++
		r.recordPresentation("update", *source)
		r.marks = slices.DeleteFunc(r.marks, func(m Annotation) bool { return m.SourceID == a.SourceID })
		for i := range r.grants {
			g := &r.grants[i]
			if g.SourceID == a.SourceID {
				g.Epoch++
				g.Requested = false
				g.Allowed = g.MemberID == actor && !g.Blocked && r.annotationsEnabled
			}
		}
	case "stop_present":
		index := slices.IndexFunc(r.presentations, func(p Presentation) bool { return p.ID == a.SourceID })
		if index < 0 {
			return invalid("Presentation no longer exists")
		}
		source := r.presentations[index]
		if source.MemberID != actor && actor != r.host {
			return forbidden("Only presenter or host may stop this source")
		}
		r.stopSource(a.SourceID)
		if actor == r.host && source.MemberID != actor {
			m := r.members[source.MemberID]
			m.view.PresenterAllowed = false
			m.presentUntil = nil
		}
	case "subscribe":
		index := slices.IndexFunc(r.presentations, func(p Presentation) bool { return p.ID == a.SourceID && p.Generation == a.SourceGeneration })
		if index < 0 {
			return invalid("Presentation generation expired")
		}
		source := r.presentations[index]
		if source.MemberID == actor && a.Tier != Hidden {
			return invalid("Use your local preview")
		}
		to := r.host
		r.event(&to, Event{Type: "subscription", MemberID: actor, SourceID: a.SourceID, SourceGeneration: a.SourceGeneration, Tier: a.Tier})
	default:
		return invalid("Invalid presentation action")
	}
	return nil
}
