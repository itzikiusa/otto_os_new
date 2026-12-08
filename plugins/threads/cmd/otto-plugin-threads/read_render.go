package main

import (
	"errors"
	"math"
)

type readRenderRequest struct {
	Sessions    []sessionDisplay   `json:"sessions"`
	Attachments []queueAttachments `json:"attachments"`
}

// Keep this to the public scalar suffix of RuntimeSession. The host renders
// identity, access, native keys, and server-owned metadata separately.
type sessionDisplay struct {
	TitleAuto      bool    `json:"title_auto,omitempty"`
	LastTurnStatus string  `json:"last_turn_status,omitempty"`
	LastErrorClass *string `json:"last_error_class,omitempty"`
}

type queueAttachments struct {
	Images uint32 `json:"images"`
	Files  uint32 `json:"files"`
}

func (req readRenderRequest) render() (any, error) {
	switch {
	case len(req.Sessions) > 0 && len(req.Sessions) <= 500 && req.Attachments == nil:
		return req.Sessions, nil
	case len(req.Attachments) > 0 && len(req.Attachments) <= 20 && req.Sessions == nil:
		counts := make([]uint32, len(req.Attachments))
		for i, row := range req.Attachments {
			counts[i] = uint32(min(uint64(row.Images)+uint64(row.Files), math.MaxUint32))
		}
		return counts, nil
	default:
		return nil, errors.New("invalid Threads read render")
	}
}
