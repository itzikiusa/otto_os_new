package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkflowReviewNodeRequiresActualHost(t *testing.T) {
	s, _, _, _ := workflowService(t)
	_, _, e := s.executeReviewRun(context.Background(), "unread", Node{Kind: "review_run", Params: json.RawMessage(`{}`)}, json.RawMessage(`{}`), nil)
	if e == nil || !strings.Contains(e.Error(), "actual Review workflow host unavailable") {
		t.Fatal(e)
	}
	s.Close()
	options := s.o
	options.Reviews = &WorkflowReviewHost{}
	if owned, e := NewService(options); e == nil {
		owned.Close()
		t.Fatal("empty review host admitted")
	}
}
