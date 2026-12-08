package sessionmanager

import (
	"otto/internal/pty"
	"otto/internal/sessionnetwork"
)

func (m *Manager) networksRuntime() *sessionnetwork.Networks {
	if m.options.Networks != nil {
		return m.options.Networks
	}
	return m.networks
}
func (m *Manager) NetworkStatus(id string) sessionnetwork.Status {
	return m.networksRuntime().Status(id)
}
func applyNetworkEnv(spec *pty.CommandSpec, prepared *sessionnetwork.Prepared) {
	if prepared == nil {
		return
	}
	replaced := make(map[string]bool, len(prepared.Env))
	for _, pair := range prepared.Env {
		replaced[pair[0]] = true
	}
	kept := spec.Env[:0]
	for _, pair := range spec.Env {
		if !replaced[pair[0]] {
			kept = append(kept, pair)
		}
	}
	spec.Env = append(kept, prepared.Env...)
}
