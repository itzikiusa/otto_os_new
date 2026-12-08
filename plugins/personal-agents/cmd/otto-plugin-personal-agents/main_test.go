package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestWorkerMatchesSourceCadenceOracle(t *testing.T) {
	fixturePath := "../../internal/cadence/testdata/"
	inputs, err := os.ReadFile(fixturePath + "oracle-input.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	outputs, err := os.ReadFile(fixturePath + "oracle-output.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var requests bytes.Buffer
	rows := bufio.NewScanner(bytes.NewReader(inputs))
	for rows.Scan() {
		fmt.Fprintf(&requests, "{\"version\":1,\"input\":%s}\n", rows.Bytes())
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var replies bytes.Buffer
	if err := serve(&requests, &replies); err != nil {
		t.Fatal(err)
	}
	actual := bufio.NewScanner(&replies)
	oracle := bufio.NewScanner(bytes.NewReader(outputs))
	count := 0
	for oracle.Scan() {
		if !actual.Scan() {
			t.Fatalf("missing worker reply for source row %d", count)
		}
		var reply struct {
			Version int             `json:"version"`
			Output  json.RawMessage `json:"output"`
			Error   string          `json:"error"`
		}
		if err := json.Unmarshal(actual.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(json.RawMessage(oracle.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if reply.Version != 1 || reply.Error != "" || !bytes.Equal(reply.Output, want) {
			t.Fatalf("source row %d: expected %s, reply %s", count, oracle.Bytes(), actual.Bytes())
		}
		count++
	}
	if count != 587 || actual.Scan() || actual.Err() != nil || oracle.Err() != nil {
		t.Fatalf("unexpected fixture end after %d rows: %v / %v", count, actual.Err(), oracle.Err())
	}
}

func TestWorkerEnvelopeRejectsBadRequestAndContinues(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"version":2,"input":{}}`,
		`{"version":1,"input":{"op":"lookup-providers"}}`,
		`{"version":1,"input":{"op":"next","spec":{}}}`,
		`{"version":1,"input":{"op":"next","tzdb":"2099a"}}`,
		`{"version":1,"input":{"op":"next","spec":{"cadence":"once","run_at":"2026-06-26T00:00:00Z"},"now":"2026-06-26T00:00:01Z"}}`,
	}, "\n"))
	var actual bytes.Buffer
	if err := serve(input, &actual); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		`{"version":1,"error":"invalid worker request"}`,
		`{"version":1,"error":"invalid cadence operation"}`,
		`{"version":1,"error":"missing cadence time"}`,
		`{"version":1,"error":"unsupported cadence timezone database"}`,
		`{"version":1,"output":{"value":null}}`,
	}, "\n") + "\n"
	if actual.String() != want {
		t.Fatalf("expected %s, got %s", want, actual.String())
	}
}

func TestWorkerDuePlanDistinguishesRearmedDailyAndUnservedOnce(t *testing.T) {
	input := strings.NewReader(strings.Join([]string{
		`{"version":1,"input":{"op":"plan","spec":{"cadence":"daily","at":"09:00"},"now":"2026-06-26T14:00:01Z","armed":"2026-06-26T14:00:00Z"}}`,
		`{"version":1,"input":{"op":"plan","spec":{"cadence":"once","run_at":"2026-06-26T09:00:00Z"},"now":"2026-06-26T14:00:01Z","armed":"2026-06-26T14:00:00Z"}}`,
		`{"version":1,"input":{"op":"plan","spec":{"cadence":"once","run_at":"2026-06-26T09:00:00Z"},"now":"2026-06-26T14:00:01Z","armed":"2026-06-26T14:00:00Z","last":"2026-06-26T09:00:00Z"}}`,
	}, "\n"))
	var reply bytes.Buffer
	if err := serve(input, &reply); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		`{"version":1,"output":{"value":false}}`,
		`{"version":1,"output":{"value":true}}`,
		`{"version":1,"output":{"value":false}}`,
	}, "\n") + "\n"
	if reply.String() != want {
		t.Fatalf("expected %s, got %s", want, reply.String())
	}
}

func TestWorkerPreviewsBoundedDSTCadence(t *testing.T) {
	var reply bytes.Buffer
	input := strings.NewReader(`{"version":1,"input":{"op":"preview","spec":{"cadence":"daily","at":"02:30"},"now":"2026-03-07T00:00:00Z","zone":"America/New_York","limit":3}}`)
	if err := serve(input, &reply); err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"output":{"value":["2026-03-07T07:30:00Z","2026-03-08T07:00:00Z","2026-03-09T06:30:00Z"]}}` + "\n"
	if reply.String() != want {
		t.Fatalf("expected %s, got %s", want, reply.String())
	}
}

func TestWorkerPlansScheduledTaskTick(t *testing.T) {
	var reply bytes.Buffer
	input := `{"version":1,"input":{"op":"plan","tzdb":"2025b","now":"2026-03-08T06:45:00Z","tasks":[
		{"spec":{"cadence":"once","run_at":"2026-03-08T06:00:00Z"},"armed":"2026-03-08T06:30:00Z"},
		{"spec":{"cadence":"interval","every_min":10},"last":"2026-03-08T06:42:00Z"},
		{"spec":{"cadence":"daily","at":"02:30"},"zone":"America/New_York","armed":"2026-03-08T05:00:00Z"},
		{"spec":{"cadence":"once","run_at":"2026-03-08T06:00:00Z"},"last":"2026-03-08T06:00:00Z"},
		{"spec":{"cadence":"cron","expr":"30 1 * * *"},"zone":"America/New_York","created":"2026-03-08T05:00:00Z"}
	]}}`
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(input)); err != nil {
		t.Fatal(err)
	}
	if err := serve(&compact, &reply); err != nil {
		t.Fatal(err)
	}
	want := `{"version":1,"output":{"value":[{"due":true,"next":null},{"due":false,"next":"2026-03-08T06:52:00Z"},{"due":false,"next":"2026-03-08T07:00:00Z"},{"due":false,"next":null},{"due":true,"next":null}]}}` + "\n"
	if reply.String() != want {
		t.Fatalf("expected %s, got %s", want, reply.String())
	}
}

func TestWorkerRejectsInvalidScheduledTaskBatch(t *testing.T) {
	now := `"now":"2026-03-08T06:45:00Z"`
	oversized := strings.Repeat("{},", maxTaskTickRows) + "{}"
	for _, input := range []json.RawMessage{
		json.RawMessage(`{"op":"plan","tasks":[{}]}`),
		json.RawMessage(`{"op":"plan",` + now + `,"tasks":[]}`),
		json.RawMessage(`{"op":"plan",` + now + `,"tasks":[` + oversized + `]}`),
	} {
		if _, err := evaluate(input); err == nil {
			t.Fatalf("accepted an invalid scheduled task batch: %s", input)
		}
	}
}

func TestProactivePlanAppliesBudgetSpacingAndStableGoalOrder(t *testing.T) {
	input := `{"version":1,"input":{"op":"plan","now":"2026-10-03T12:00:00Z","proactive":[` +
		`{"runs_per_day":4,"used":0,"eligible_last":["2026-10-02T06:00:00Z","2026-10-02T01:00:00Z",null,null]},` +
		`{"runs_per_day":4,"used":0,"eligible_last":["2026-10-03T06:00:00Z","2026-10-02T10:00:00Z"]},` +
		`{"runs_per_day":4,"used":0,"eligible_last":["2026-10-03T06:00:00.001Z",null]},` +
		`{"runs_per_day":4,"used":4,"eligible_last":[null]},` +
		`{"runs_per_day":4,"used":0,"eligible_last":["2026-10-03T13:00:00Z",null]},` +
		`{"runs_per_day":0,"used":1,"eligible_last":[null]},` +
		`{"runs_per_day":25,"used":23,"eligible_last":["2026-10-03T11:00:00Z","2026-10-03T11:00:00Z"]},` +
		`{"runs_per_day":6,"used":0,"eligible_last":[]}]}}`
	var output bytes.Buffer
	if err := serve(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	const want = "{\"version\":1,\"output\":{\"value\":[2,1,null,null,null,null,0,null]}}\n"
	if output.String() != want {
		t.Fatalf("want %s, got %s", want, output.String())
	}
}

func TestWorkerPlansDeliveryAndRetryParity(t *testing.T) {
	const (
		destNone   = "ff0f08b1aa6194023a4e4fadb848e1a977cb9f23c42b5d9cda8ea2552d9d1f73"
		destSlackA = "67835d52d23ccb9556612209774581832da3b0c806ca3c340ab55931b2f77571"
		destSlackB = "11dc590f59bb1afdd7ab8e0556332a42faab801e0784cc45e7b5711306e03f4b"
		hashNone   = "d1:" + destNone + ":s1:b94d27b9934d3e08"
		hashSlackA = "d1:" + destSlackA + ":s1:b94d27b9934d3e08"
		hashSlackB = "d1:" + destSlackB + ":s1:b94d27b9934d3e08"
	)
	input := strings.NewReader(strings.Join([]string{
		`{"version":1,"input":{"op":"delivery","delivery":{"destination_digest":"` + destNone + `","destination_kind":"none","mode":"scheduled","report":"hello world","report_error":false}}}`,
		`{"version":1,"input":{"op":"delivery","delivery":{"destination_digest":"` + destSlackA + `","destination_kind":"slack","mode":"scheduled","report":"hello world","report_error":false}}}`,
		`{"version":1,"input":{"op":"delivery","delivery":{"destination_digest":"` + destSlackA + `","destination_kind":"slack","mode":"scheduled","report":"  hello\n\tworld  ","prev_report_hash":"` + hashSlackA + `","report_error":false}}}`,
		`{"version":1,"input":{"op":"delivery","delivery":{"destination_digest":"` + destSlackB + `","destination_kind":"slack","mode":"scheduled","report":"hello world","prev_report_hash":"` + hashSlackA + `","report_error":false}}}`,
		`{"version":1,"input":{"op":"delivery","delivery":{"destination_digest":"` + destSlackA + `","destination_kind":"slack","mode":"proactive","report":"hello world","report_error":false}}}`,
		`{"version":1,"input":{"op":"delivery","delivery":{"destination_digest":"` + destSlackA + `","destination_kind":"slack","mode":"scheduled","report":"hello world","prev_report_hash":"` + hashSlackA + `","report_error":true}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"settled","turn_status":"failed","error_class":"provider","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"settled","turn_status":"interrupted","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"create_failed","retryable":false,"canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":2,"max_attempts":2,"mode":"scheduled","ended":"settled","turn_status":"failed","error_class":"provider","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"server_restart","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"deadline","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"no_progress","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"background_limit","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"loop_guard","canceled":false}}}`,
		`{"version":1,"input":{"op":"retry","retry":{"attempt":1,"max_attempts":2,"mode":"scheduled","ended":"settled","turn_status":"failed","error_class":"usage_limit","canceled":false}}}`,
		`{"version":1,"input":{"op":"delivery"}}`,
		`{"version":1,"input":{"op":"retry"}}`,
	}, "\n"))
	var reply bytes.Buffer
	if err := serve(input, &reply); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		`{"version":1,"output":{"value":{"report_hash":"` + hashNone + `","unchanged":false,"deliver":false,"skipped_delivery":false}}}`,
		`{"version":1,"output":{"value":{"report_hash":"` + hashSlackA + `","unchanged":false,"deliver":true,"skipped_delivery":false}}}`,
		`{"version":1,"output":{"value":{"report_hash":"` + hashSlackA + `","unchanged":true,"deliver":false,"skipped_delivery":true}}}`,
		`{"version":1,"output":{"value":{"report_hash":"` + hashSlackB + `","unchanged":false,"deliver":true,"skipped_delivery":false}}}`,
		`{"version":1,"output":{"value":{"report_hash":"` + hashSlackA + `","unchanged":false,"deliver":false,"skipped_delivery":true}}}`,
		`{"version":1,"output":{"value":{"report_hash":"` + hashSlackA + `","unchanged":true,"deliver":false,"skipped_delivery":false}}}`,
		`{"version":1,"output":{"value":{"retry":true,"backoff_ms":3000,"reason":"provider_failed"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"interrupted"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"non_retryable_failure"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"attempts_exhausted"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"server_restart"}}}`,
		`{"version":1,"output":{"value":{"retry":true,"backoff_ms":3000,"reason":"stuck"}}}`,
		`{"version":1,"output":{"value":{"retry":true,"backoff_ms":3000,"reason":"stuck"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"non_retryable_end"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"non_retryable_end"}}}`,
		`{"version":1,"output":{"value":{"retry":false,"backoff_ms":0,"reason":"non_retryable_class"}}}`,
		`{"version":1,"error":"invalid delivery plan"}`,
		`{"version":1,"error":"invalid retry plan"}`,
	}, "\n") + "\n"
	if reply.String() != want {
		t.Fatalf("expected:\n%s\ngot:\n%s", want, reply.String())
	}
}
