package workflowhttp

import (
	"context"
	"testing"
)

func TestWorkflowChatAlreadyCanceledInvocationDoesNotReply(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := trigger.TryControl(ctx, workflowChatMessage(f, "help")); got != nil {
		t.Fatal("canceled invocation replied", got)
	}
}
