package personalagentsrepo

import (
	"context"
	"testing"
)

func TestSourceNilRawValueMaterializesNullConsistently(t *testing.T) {
	_, r := privateRepo(t)
	a := newTestAgent(t, r)
	s, e := r.CreateSchedule(context.Background(), NewAgentSchedule{AgentID: a.ID})
	if e != nil || string(s.Schedule) != "null" {
		t.Fatal(s, e)
	}
}
