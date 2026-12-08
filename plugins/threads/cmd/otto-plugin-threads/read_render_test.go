package main

import (
	"encoding/json"
	"testing"
)

func TestReadRender(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"read_render":{"sessions":[{},{"title_auto":true},{"last_turn_status":"failed","last_error_class":"provider"}]}}`,
			`[{},{"title_auto":true},{"last_turn_status":"failed","last_error_class":"provider"}]`},
		{`{"read_render":{"attachments":[{"images":1,"files":2},{"images":0,"files":0},{"images":4294967295,"files":1}]}}`,
			`[3,0,4294967295]`},
		{`{"read_render":{"sessions":[{}],"attachments":[{"images":1,"files":1}]}}`, ""},
		{`{"read_render":{"sessions":[{}]},"items":[{"kind":"reasoning"}]}`, ""},
	} {
		reply := process([]byte(`{"version":1,"input":` + tc.input + `}`))
		got, err := json.Marshal(reply.Output)
		if tc.want == "" {
			if reply.Error == "" || reply.Output != nil {
				t.Fatalf("accepted %s", tc.input)
			}
		} else if err != nil || reply.Error != "" || string(got) != tc.want {
			t.Fatalf("input %s output %s worker error %q marshal %v", tc.input, got, reply.Error, err)
		}
	}
}
