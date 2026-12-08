package swarmrepo

import "testing"

func TestSourceInlineCommentDomainFieldsRemainWireFields(t *testing.T) {
	_ = SwarmGoal{Kind: "standing", Status: "pending"}
	_ = SwarmChannelTrigger{Channel: "slack"}
}
