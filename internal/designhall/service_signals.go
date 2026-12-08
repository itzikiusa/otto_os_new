package designhall

import (
	"context"
	"encoding/json"
	"otto/internal/rustdebug"
)

type SignalInput struct {
	ArtifactID, Kind                string
	VersionID, ActorKind, SessionID *string
	Payload                         *json.RawMessage
}

func (s *Service) RecordSignal(ctx context.Context, a DesignArtifact, in SignalInput, actor Author) (DesignSignal, error) {
	if !inStrings(in.Kind, SignalKinds()) {
		return DesignSignal{}, invalidContent("unknown signal kind " + rustdebug.Quote(in.Kind))
	}
	kind := actor.Kind
	if in.ActorKind != nil {
		kind = *in.ActorKind
	}
	if !inStrings(kind, authorKinds) {
		return DesignSignal{}, invalidContent("unknown actor_kind " + rustdebug.Quote(kind))
	}
	if in.VersionID != nil {
		if _, e := s.ResolveVersion(ctx, a, *in.VersionID); e != nil {
			return DesignSignal{}, e
		}
	}
	var raw json.RawMessage
	if in.Payload != nil {
		raw = *in.Payload
	}
	payload, e := BoundJSON(raw, MaxSignalPayloadBytes, "signal payload")
	if e != nil {
		return DesignSignal{}, e
	}
	if e = CheckSignalPayload(in.Kind, payload); e != nil {
		return DesignSignal{}, e
	}
	session := in.SessionID
	if session == nil {
		session = actor.SessionID
	}
	return s.recordSignalRow(ctx, NewSignal{WorkspaceID: a.WorkspaceID, ArtifactID: a.ID, VersionID: in.VersionID, Kind: in.Kind, ActorKind: kind, ActorID: actor.ID, SessionID: session, Payload: payload})
}
