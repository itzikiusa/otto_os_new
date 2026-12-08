package jenkins

import "testing"

func TestStageProjection(t *testing.T) {
	for _, test := range []struct {
		name      string
		operation string
		body      string
		want      string
	}{
		{
			name:      "nested graph and ASCII status",
			operation: "stage_graph",
			body: `{"data":{"stages":[{"id":"6","name":"Test","state":"RUNNING",` +
				`"startTimeMillis":9007199254740993,"totalDurationMillis":15,"children":[` +
				`{"id":"7","name":"Unit","state":"FAILED",` +
				`"startTimeMillis":-9223372036854775808,"totalDurationMillis":4},` +
				`{"id":"8","name":"Integration","state":"CAFÉ"}]}]}}`,
			want: `{"source":"graph_view","stages":[{"id":"6","name":"Test","status":"running",` +
				`"start_ms":9007199254740993,"duration_ms":15,"children":[` +
				`{"id":"7","name":"Unit","status":"failed","start_ms":-9223372036854775808,` +
				`"duration_ms":4,"children":[]},` +
				`{"id":"8","name":"Integration","status":"cafÉ","start_ms":0,"duration_ms":0,"children":[]}]}]}`,
		},
		{
			name:      "flat stage view status aliases",
			operation: "stage_view",
			body: `{"stages":[{"id":"9","name":"Review","status":"PAUSED_PENDING_INPUT",` +
				`"startTimeMillis":18,"durationMillis":7,"children":[{}]},` +
				`{"id":"10","name":"Build","status":"IN_PROGRESS","startTimeMillis":9223372036854775808},` +
				`{"id":"11","name":"Publish","status":"NOT_EXECUTED","durationMillis":3.0}]}`,
			want: `{"source":"stage_view","stages":[` +
				`{"id":"9","name":"Review","status":"paused","start_ms":18,"duration_ms":7,"children":[]},` +
				`{"id":"10","name":"Build","status":"running","start_ms":0,"duration_ms":0,"children":[]},` +
				`{"id":"11","name":"Publish","status":"skipped","start_ms":0,"duration_ms":0,"children":[]}]}`,
		},
		{
			name:      "null graph stage list",
			operation: "stage_graph",
			body:      `{"data":{"stages":null}}`,
			want:      `{"source":"graph_view","stages":[]}`,
		},
		{
			name:      "absent and malformed optional fields",
			operation: "stage_view",
			body:      `{"stages":[null,{"id":2}]}`,
			want: `{"source":"stage_view","stages":[` +
				`{"id":"","name":"","status":"","start_ms":0,"duration_ms":0,"children":[]},` +
				`{"id":"","name":"","status":"","start_ms":0,"duration_ms":0,"children":[]}]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := Project(Input{Operation: test.operation, Body: test.body})
			if err != nil {
				t.Fatal(err)
			}
			requireJSON(t, result, test.want)
		})
	}
}

func TestStageProjectionRejectsMalformedDocuments(t *testing.T) {
	for _, operation := range []string{"stage_graph", "stage_view"} {
		for _, body := range []string{`{"stages":[}}`, `{} {}`} {
			if _, err := Project(Input{Operation: operation, Body: body}); err == nil {
				t.Fatalf("%s accepted %s", operation, body)
			}
		}
	}
}
