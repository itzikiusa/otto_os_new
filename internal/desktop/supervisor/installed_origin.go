package supervisor

// APIOrigin is the validated captured installed daemon origin. It conveys no
// authenticated user token or running-process ownership. Closed hosts expose no
// new startup authority.
func (h *Host) APIOrigin() string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.service == nil {
		return ""
	}
	return h.service.options.APIOrigin
}
