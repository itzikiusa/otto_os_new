package events

// NewSharedRingBusTestPair exposes only a test fixture to external tests. Both
// facades share the exact internal ring, while each Mutex/Once is fresh zero
// state. Only the selected bus owns cleanup; never run/close the extra facade.
func NewSharedRingBusTestPair(capacity int) (selected, facade *Bus, err error) {
	selected, err = NewBus(capacity)
	if err != nil {
		return nil, nil, err
	}
	return selected, &Bus{internal: selected.internal}, nil
}
