package main

import (
	"encoding/json"
	"testing"
)

func TestArchivedTimelineMessageBudget(t *testing.T) {
	const turns = `"turns":[{"id":"a","ordinal":10},{"id":"b","ordinal":20},{"id":"c","ordinal":30}],"before_turn":30,"limit_turns":5,"max_lines":100,"compact":true`
	const nativeItems = `,"items":[{"id":"m1","turn_id":"a","ordinal":1,"lines":101},{"id":"m2","turn_id":"b","ordinal":2,"lines":4}]`
	const timelineItems = `,"items":[{"id":"m1","turn_id":"a","ordinal":1},{"id":"m2","turn_id":"b","ordinal":2}]`
	const measures = `,"message_lines":[{"index":0,"text_bytes":9900,"newlines":1},{"index":1,"text_bytes":101,"newlines":1,"attachments":1}]`
	frame := func(input string) response {
		return process([]byte(`{"version":1,"input":{` + input + `}}`))
	}
	timeline := `"history_timeline":{` + turns + timelineItems + measures + `}`
	legacy := `"history":{` + turns + nativeItems + `}`
	want := `{"turns":[1],"items":[{"index":1}],"requests":[],"plans":[],"keep_metadata":false,"oldest_turn":20,"older_turns":1}`
	for _, input := range []string{timeline, legacy} {
		reply := frame(input)
		got, err := json.Marshal(reply.Output)
		if err != nil || reply.Error != "" || string(got) != want {
			t.Fatalf("result %s, worker error %q, marshal %v", got, reply.Error, err)
		}
	}
	for _, input := range []string{
		timeline + "," + legacy,
		`"history_timeline":{` + turns + nativeItems + measures + `}`,
		`"history_timeline":{` + turns + timelineItems + `,"message_lines":[{"index":-1}]}`,
		`"history_timeline":{` + turns + timelineItems + `,"message_lines":[{"index":0},{"index":0}]}`,
		`"history_timeline":{` + turns + timelineItems + `,"message_lines":[{"index":0,"text_bytes":0,"newlines":1}]}`,
	} {
		if reply := frame(input); reply.Error == "" || reply.Output != nil {
			t.Fatalf("accepted invalid input %s", input)
		}
	}
}
