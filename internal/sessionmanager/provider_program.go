package sessionmanager

// ProviderProgram is the source manager.provider_program seam. Resolve through
// the manager's actual shared provider registry, preserving enabled/provider
// discovery and configured command behavior without constructing another one.
func (m *Manager) ProviderProgram(provider string) (string, bool) {
	return m.providers.ProgramFor(provider)
}
