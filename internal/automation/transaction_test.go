package automation

import (
	"context"
	"strings"
	"testing"
)

func TestCanceledTransactionReportsSourceBeginLabelWithoutMutation(t *testing.T) {
	r, _ := scheduledFixture(t)
	v := taskFixture(t, r)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e := r.Update(ctx, v.ID, ScheduledTaskPatch{Name: pointer("uncommitted")})
	if e == nil || !strings.HasPrefix(e.Error(), "internal: begin scheduled task edit: ") {
		t.Fatal(e)
	}
	after, e := r.Get(context.Background(), v.ID)
	must(t, e)
	if after.Name != v.Name {
		t.Fatal(after)
	}
}
