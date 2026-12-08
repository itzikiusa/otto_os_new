package personalagents

import "otto/internal/personalagentsrepo"

type Ownership uint8

const (
	Owner Ownership = iota
	Ownerless
	Other
)

// OwnershipOf is the source predicate shared by directed-run and HTTP writes.
// Empty stored owners are historical ownerless presets; whitespace is an owner.
func OwnershipOf(agent personalagentsrepo.PersonalAgent, userID string) Ownership {
	if agent.CreatedBy == nil || *agent.CreatedBy == "" {
		return Ownerless
	}
	if *agent.CreatedBy == userID {
		return Owner
	}
	return Other
}
