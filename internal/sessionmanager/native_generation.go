package sessionmanager

import (
	"bytes"
	"context"
	"encoding/json"
	"math"

	"otto/internal/core"
	"otto/internal/sessionmodel"
)

const nativeCodexTransport = "codex_app_server"

// A child process generation of the existing Session, not another session
// registry/model. The concrete Unix owner is the admitted codexapp.Client.
type nativeProcess interface {
	Close() error
	Done() <-chan struct{}
	Wait() error
}
type nativeGeneration struct {
	client                  nativeProcess
	epoch                   uint64
	cancel                  context.CancelCauseFunc
	observerDone            chan struct{}
	accountID, providerHome string
	afterClose              func()
	experimental            *nativeExperimentalProfile
	acknowledgedModel       string
	requests                map[string]*nativePendingRequest
	// Manager.mu: greatest durable revision whose invalidation was attempted.
	// This is connection-local UI delivery state, not an attention watermark.
	lastControlRevision uint64
}

func selectNativeTransport(kind sessionmodel.Kind, provider string, obj map[string]json.RawMessage) (bool, error) {
	if raw, exists := obj["native_experimental_api"]; exists {
		var enabled bool
		if string(raw) == "null" || json.Unmarshal(raw, &enabled) != nil {
			return false, failure(core.Invalid, "native_experimental_api must be a boolean")
		}
		if enabled {
			var transport string
			_ = json.Unmarshal(obj["agent_transport"], &transport)
			if kind != sessionmodel.Agent || provider != "codex" || transport != nativeCodexTransport {
				return false, failure(core.Invalid, "experimental API requires explicit native Codex transport")
			}
		}
	}
	raw, present := obj["agent_transport"]
	if !present || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false, nil
	}
	var transport string
	if json.Unmarshal(raw, &transport) != nil {
		return false, failure(core.Invalid, "agent_transport must be pty or codex_app_server")
	}
	switch transport {
	case "pty":
		return false, nil
	case nativeCodexTransport:
		if kind != sessionmodel.Agent || provider != "codex" {
			return false, failure(core.Invalid, "native stdio transport is supported only for Codex agent sessions")
		}
		return true, nil
	default:
		return false, failure(core.Invalid, "unknown agent_transport; choose pty or codex_app_server")
	}
}
func isNativeSession(row sessionmodel.Session) bool {
	return stringField(metadata(row.Meta), "agent_transport") == nativeCodexTransport
}

// Caller holds Manager.mu. A missing PTY does not mean this generation exited.
func nativeAliveLocked(s *sessionState) bool {
	if s == nil || s.removed || s.native == nil || s.native.epoch != s.nativeEpoch {
		return false
	}
	select {
	case <-s.native.client.Done():
		return false
	default:
		return true
	}
}

// Caller holds Manager.mu and the lifecycle lock (except emergency shutdown).
// Detach before Close so the old observer cannot retire a replacement owner.
func (m *Manager) detachNativeLocked(s *sessionState) *nativeGeneration {
	g := s.native
	if g != nil {
		s.native = nil
		if s.nativeEpoch < math.MaxUint64 {
			s.nativeEpoch++
		}
	}
	return g
}
func closeNative(g *nativeGeneration) {
	if g == nil {
		return
	}
	_ = g.client.Close()
	g.cancel(context.Canceled)
	if g.afterClose != nil {
		g.afterClose()
	}
}

// Failed native admission created this exact row/slot but published no success.
// Never erase a replacement pointer or recreate a removed registry entry.
func (m *Manager) discardNativeAdmission(s *sessionState) {
	if s == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[s.id] != s || s.native != nil || s.handle != nil {
		return
	}
	s.removed = true
	delete(m.sessions, s.id)
	m.slotEpoch++
	for sub := range s.grids {
		sub.closed = true
		close(sub.changed)
		delete(s.grids, sub)
	}
	for sub := range s.evictions {
		sub.closed = true
		if sub.pending == 0 {
			close(sub.changed)
		}
		delete(s.evictions, sub)
	}
}
