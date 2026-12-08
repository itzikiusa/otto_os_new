package bridge

// CurrentWindowLabel refreshes the native owner's label using this sealed
// caller's live document lease. Native providers call it inside WithNativeCaller
// on AppKit's main queue, immediately before using the borrowed current window.
// It does not change the dispatch snapshot or the UI's persistence identity.
func (c Caller) CurrentWindowLabel() (string, error) {
	if c.transport == nil {
		return "", ErrUnauthorized
	}
	current, err := c.transport.caller(c.frame)
	if err != nil {
		return "", err
	}
	return current.windowLabel, nil
}
