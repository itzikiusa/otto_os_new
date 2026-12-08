package sandbox

// AgentDataDirectories returns the source work-area list without exposing mutable policy state.
func AgentDataDirectories() []string { return append([]string(nil), agentDataSubdirs...) }
