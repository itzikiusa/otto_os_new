package sessionmanager

// ProviderNames returns the actual registry's currently enabled provider names.
// Channel routing uses this same authority as the manager's provider picker.
func (m *Manager) ProviderNames() []string { return m.providers.Names() }
