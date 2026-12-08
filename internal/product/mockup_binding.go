package product

func (m *MockupAssist) UsesService(s *Service) bool {
	return m != nil && s != nil && m.options.Runtime.options.Service == s
}
