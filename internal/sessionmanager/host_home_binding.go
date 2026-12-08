package sessionmanager

// UsesHome observes the actual captured default provider home. Exact spelling
// is deliberate: it does not resolve aliases or introduce directory policy.
func (m *Manager) UsesHome(home string) bool { return m != nil && m.options.Home == home }
