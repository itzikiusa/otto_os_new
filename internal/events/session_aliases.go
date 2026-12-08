package events

import "otto/internal/sessionmodel"

// Session aliases preserve the event API while persistence shares the same domain leaf.
type SessionRecord = sessionmodel.Session
type SessionKind = sessionmodel.Kind
type SessionState = sessionmodel.Status

const (
	SessionKindAgent          = sessionmodel.Agent
	SessionKindConnection     = sessionmodel.Connection
	SessionStateRunning       = sessionmodel.Running
	SessionStateWorking       = sessionmodel.Working
	SessionStateIdle          = sessionmodel.Idle
	SessionStateExited        = sessionmodel.Exited
	SessionStateReconnectable = sessionmodel.Reconnectable
)
