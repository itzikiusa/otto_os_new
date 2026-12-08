package personalagents

import (
	"otto/internal/personalagentsrepo"
	"testing"
)

func TestSourceOwnershipSharedWithDirectiveHosts(t *testing.T) {
	for _, test := range []struct {
		owner *string
		user  string
		want  Ownership
	}{{nil, "u", Ownerless}, {str(""), "u", Ownerless}, {str("u"), "u", Owner}, {str("other"), "u", Other}, {str(" "), "u", Other}} {
		if got := OwnershipOf(personalagentsrepo.PersonalAgent{CreatedBy: test.owner}, test.user); got != test.want {
			t.Fatal(test.owner, test.user, got, test.want)
		}
	}
}
