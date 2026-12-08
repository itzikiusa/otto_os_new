package review

import "otto/internal/serdejson"

// AgentStateJSONSchema is the existing source DTO visitor, shared with the
// conditional seed extractor so nested errors retain their source field path.
func AgentStateJSONSchema() serdejson.Schema { return agentStateSchema }

// FindingJSONSchema shares the nested source review finding visitor.
func FindingJSONSchema() serdejson.Schema { return findingSchema }
