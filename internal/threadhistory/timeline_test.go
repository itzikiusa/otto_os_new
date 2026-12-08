package threadhistory

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSavedPlainTimelineConsumesOnlyEquivalentWorkerPage(t *testing.T) {
	const accepted = `{"turns":[1],"items":[{"index":1}],"requests":[],"plans":[],"keep_metadata":false,"oldest_turn":2,"older_turns":1}`
	p := savedProjection{
		turns: []savedEntity{{ID: "retained-first", Ordinal: 1, Status: "completed"},
			{ID: "retained-middle", Ordinal: 2, Status: "completed"}, {ID: "retained-last", Ordinal: 3, Status: "completed"}},
		items: []savedItem{
			{savedEntity: savedEntity{ID: "item-first", TurnID: "retained-first", Ordinal: 1, Status: "completed"},
				Kind: "user_message", Text: strings.Repeat("a", 10000)},
			{savedEntity: savedEntity{ID: "item-middle", TurnID: "retained-middle", Ordinal: 2, Status: "completed"},
				Kind: "assistant_message", Text: "é界\n", Attachments: []json.RawMessage{json.RawMessage("{}")}},
			{savedEntity: savedEntity{ID: "item-last", TurnID: "retained-last", Ordinal: 3, Status: "completed"},
				Kind: "assistant_message", Text: "fixture-latest"},
		},
	}
	before, budget := uint32(3), uint64(100)
	opts := Options{BeforeTurn: &before, MaxLines: &budget, Compact: true,
		PlanOlder: func(_ context.Context, input []byte) (json.RawMessage, error) {
			for _, forbidden := range []string{"retained-first", "item-middle", "é界", "fixture-latest"} {
				if strings.Contains(string(input), forbidden) {
					t.Fatal("worker input contained an original string")
				}
			}
			var wire struct {
				Timeline workerTimeline `json:"history_timeline"`
			}
			if err := json.Unmarshal(input, &wire); err != nil {
				t.Fatal(err)
			}
			if got := wire.Timeline.Messages[1]; got.TextBytes != 6 || got.Newlines != 1 || got.Attachments != 0 {
				t.Fatalf("worker byte count drifted from the existing message model: %+v", got)
			}
			return json.RawMessage(accepted), nil
		}}
	page, ok := p.tryTimeline(context.Background(), opts)
	if !ok || len(page.Items) != 1 || page.Items[0].Index != 1 || page.OlderTurns != 1 {
		t.Fatal("ordinary equivalent worker page did not own the read")
	}
	budget = 150
	if _, ok := p.tryTimeline(context.Background(), opts); ok {
		t.Fatal("an understated suffix hid an eligible earlier turn")
	}
	budget = 100
	p.items[1].ParentID = "item-first"
	opts.PlanOlder = func(context.Context, []byte) (json.RawMessage, error) {
		t.Fatal("linked rows must stay with the native page projector")
		return nil, nil
	}
	if _, ok := p.tryTimeline(context.Background(), opts); ok {
		t.Fatal("link-sensitive page reached the text-only projector")
	}
}
