package outward

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"otto/internal/mcp/valuejson"
)

// Existing executed source oracle, not a newly generated golden. Compact only
// removes JSON whitespace: it does not reparse/re-emit floats or sort keys.
func TestExactSourceGitAndMiscRequestBodyWireOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/routes-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID, Tool string
		Args     json.RawMessage
		Result   struct {
			OK      bool
			HasBody bool `json:"has_body"`
			Body    json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	targeted := map[string]bool{}
	for _, tool := range []string{"open_pr_draft", "merge_pr", "create_pr", "comment_pr", "start_pr_review", "run_workflow", "consume_broker_messages", "produce_broker_message", "post_swarm_board", "broadcast_message", "open_session", "send_message", "run_goal_loop", "create_work_item", "room_post", "assistant_remember", "assistant_forget", "assistant_recall", "create_scheduled_task", "update_scheduled_task", "set_scheduled_task_enabled"} {
		targeted[tool] = true
	}
	checked := 0
	for _, tc := range cases {
		if !targeted[tc.Tool] || !tc.Result.OK || !tc.Result.HasBody {
			continue
		}
		t.Run(tc.ID, func(t *testing.T) {
			args, err := valuejson.DecodeOrdered(tc.Args)
			if err != nil {
				t.Fatal(err)
			}
			call, err := RouteFor(tc.Tool, args)
			if err != nil {
				t.Fatal(err)
			}
			got, err := valuejson.Marshal(call.Body)
			if err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			if err := json.Compact(&want, tc.Result.Body); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want.Bytes()) {
				t.Errorf("synthetic source body wire got %s want %s", got, want.Bytes())
			}
		})
		checked++
	}
	if checked < 30 {
		t.Fatalf("source body cases unexpectedly missing: %d", checked)
	}
}
