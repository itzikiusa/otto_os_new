package aws

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Original source: crates/otto-aws/src/logs.rs::groups_and_streams_normalize; source case SHA256 f515d8bbd6d8301c2007a6338dd68b086d34ae50fd9b090355d13351343458b8.
func TestOriginalAWSCase045(t *testing.T) {
	g := NormalizeLogGroups(originalAWSJSON(t, `{"logGroups":[{"logGroupName":"/aws/eks/prod/cluster","creationTime":1700000000000,"retentionInDays":30,"storedBytes":1234,"arn":"arn:aws:logs:eu-west-1:1:log-group:/aws/eks/prod/cluster:*","logGroupClass":"STANDARD"},{"nope":1}],"NextToken":"tok"}`))

	// source-assert: 1
	if len(g.Groups) != 1 {
		t.Fatal("log group field")
	}

	// source-assert: 2
	if g.Groups[0].Name != "/aws/eks/prod/cluster" {
		t.Fatal("log group field")
	}

	// source-assert: 3
	if g.Groups[0].RetentionDays == nil || *g.Groups[0].RetentionDays != 30 {
		t.Fatal("log group field")
	}

	// source-assert: 4
	if g.NextToken == nil || *g.NextToken != "tok" {
		t.Fatal("log group field")
	}
	st := NormalizeLogStreams(originalAWSJSON(t, `{"logStreams":[{"logStreamName":"kube-apiserver-abc","lastEventTimestamp":5,"firstEventTimestamp":1}]}`))

	// source-assert: 5
	if st.Streams[0].LastEventMS == nil || *st.Streams[0].LastEventMS != 5 {
		t.Fatal("log stream last timestamp")
	}

	// source-assert: 6
	if st.NextToken != nil {
		t.Fatal("absent stream page token")
	}

}

// Original source: crates/otto-aws/src/logs.rs::events_normalize_and_fallback_id; source case SHA256 76b06c994d797daf84e7045b49be55d186e23815db1ae9f6a7c3da2d845ad4da.
func TestOriginalAWSCase046(t *testing.T) {
	e := NormalizeLogEvents(originalAWSJSON(t, `{"events":[{"logStreamName":"s1","timestamp":10,"message":"hello\n","ingestionTime":11,"eventId":"e1"},{"logStreamName":"s2","timestamp":12,"message":"x"},{"message":"no ts"}],"NextToken":""}`))

	// source-assert: 1
	if len(e.Events) != 2 {
		t.Fatal("event normalization")
	}

	// source-assert: 2
	if e.Events[0].ID != "e1" {
		t.Fatal("event normalization")
	}

	// source-assert: 3
	if e.Events[1].ID != "s2:12" {
		t.Fatal("event normalization")
	}

	// source-assert: 4
	if e.NextToken != nil {
		t.Fatal("event normalization")
	}

}

// Original source: crates/otto-aws/src/logs.rs::insights_results_drop_ptr_and_align_columns; source case SHA256 340f0278c337dd8c02c62d80bf04c0193beda330c9f3468199876458e05edbb2.
func TestOriginalAWSCase047(t *testing.T) {
	r := NormalizeInsights(originalAWSJSON(t, `{"status":"Complete","results":[[{"field":"@timestamp","value":"2026-10-03 09:00:00.000"},{"field":"@message","value":"boom"},{"field":"@ptr","value":"xx"}],[{"field":"@message","value":"ok"},{"field":"level","value":"info"}]],"statistics":{"recordsMatched":2.0,"recordsScanned":10.0,"bytesScanned":512.0}}`))

	// source-assert: 1
	if !r.Done {
		t.Fatal("complete query not done")
	}
	cols := []string{}
	for _, c := range r.Result.Columns {
		cols = append(cols, c.Name)
	}

	// source-assert: 2
	if !reflect.DeepEqual(cols, []string{"@timestamp", "@message", "level"}) {
		t.Fatal("insights first-seen columns without ptr")
	}

	// source-assert: 3
	if r.Result.Rows[1][0] != nil {
		t.Fatal("insights result field")
	}

	// source-assert: 4
	if r.Result.Rows[1][1] != "ok" {
		t.Fatal("insights result field")
	}

	// source-assert: 5
	if r.Result.Stats.BytesRead == nil || *r.Result.Stats.BytesRead != 512 {
		t.Fatal("insights result field")
	}

	// source-assert: 6
	if r.RecordsMatched == nil || *r.RecordsMatched != 2.0 {
		t.Fatal("insights result field")
	}
	running := NormalizeInsights(originalAWSJSON(t, `{"status":"Running","results":[]}`))

	// source-assert: 7
	if running.Done {
		t.Fatal("running query marked done")
	}

	// source-assert: 8
	if len(running.Result.Columns) != 0 {
		t.Fatal("running columns")
	}

}

// Original source: crates/otto-aws/src/logs.rs::validation_explains_what_to_fix; source case SHA256 33f7f65ba67175c1f7d97abf4d256faac22ba10fd77fffbcc0cfca2ca123c1f0.
func TestOriginalAWSCase048(t *testing.T) {

	// source-assert: 1
	if ValidateLogGroup("/aws/lambda/my-fn") != nil {
		t.Fatal("valid log group")
	}

	// source-assert: 2
	if ValidateLogGroup("bad group") == nil {
		t.Fatal("invalid log group")
	}

	// source-assert: 3
	if ValidateLogGroup("") == nil {
		t.Fatal("empty log group")
	}
	streams, e := ParseLogStreams(ptr("a, b,,c"))
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 4
	if !reflect.DeepEqual(streams, []string{"a", "b", "c"}) {
		t.Fatal("stream splitting")
	}
	_, e = ParseLogStreams(ptr("a:b"))

	// source-assert: 5
	if e == nil {
		t.Fatal("colon stream invalid")
	}
	many := []string{}
	for i := 0; i < 101; i++ {
		many = append(many, strconv.Itoa(i))
	}
	_, e = ParseLogStreams(ptr(strings.Join(many, ",")))

	// source-assert: 6
	if e == nil {
		t.Fatal("stream count bound")
	}
	ok := InsightsRequest{Groups: []string{"/g"}, Query: "fields @message", Start: 0, End: 60000}

	// source-assert: 7
	if ValidateInsights(ok) != nil {
		t.Fatal("valid Insights request")
	}
	bad := ok
	bad.Groups = nil
	e = ValidateInsights(bad)

	// source-assert: 8
	if e == nil || !strings.Contains(e.Error(), "at least one log group") {
		t.Fatal("missing group diagnostic")
	}
	bad = ok
	bad.End = bad.Start

	// source-assert: 9
	if ValidateInsights(bad) == nil {
		t.Fatal("zero query range")
	}
	bad = ok
	bad.End = 31*24*60*60*1000 + 1
	e = ValidateInsights(bad)

	// source-assert: 10
	if e == nil || !strings.Contains(e.Error(), "31 days") {
		t.Fatal("maximum query range diagnostic")
	}

	// source-assert: 11
	if ValidateInsightsQueryID("12ab-34cd") != nil {
		t.Fatal("valid Insights ID")
	}

	// source-assert: 12
	if ValidateInsightsQueryID("x y") == nil {
		t.Fatal("invalid Insights ID")
	}

}

// Original source: crates/otto-aws/src/sqs.rs::peek_pins_visibility_timeout_to_zero; source case SHA256 f409661fc728abed1806fc6938bc2be50a1abcb227f2b31b9eb0678689ee2a50.
func TestOriginalAWSCase090(t *testing.T) {
	args, e := PeekArgs(PeekRequest{URL: "https://sqs.eu-west-1.amazonaws.com/123456789012/orders", Max: ptr(uint8(99)), VisibilityTimeout: ptr(uint32(43200))})
	if e != nil {
		t.Fatal(e)
	}
	at := func(flag string) string {
		for i, arg := range args {
			if arg == flag {
				return args[i+1]
			}
		}
		t.Fatal("missing flag", flag)
		return ""
	}

	// source-assert: 1
	if at("--visibility-timeout") != "0" {
		t.Fatal("zero visibility")
	}

	// source-assert: 2
	if at("--max-number-of-messages") != "10" {
		t.Fatal("maximum messages clamped")
	}
	count := 0
	for _, arg := range args {
		if arg == "--visibility-timeout" {
			count++
		}
	}

	// source-assert: 3
	if count != 1 {
		t.Fatal("duplicate visibility flag")
	}

}

// Original source: crates/otto-aws/src/sqs.rs::queues_normalize; source case SHA256 a99dbf110e22bf58865cdb118697137a5ffb064b31f9145ca51f38ea12967764.
func TestOriginalAWSCase091(t *testing.T) {
	q := NormalizeQueues(originalAWSJSON(t, `{"QueueUrls": ["https://sqs.eu-west-1.amazonaws.com/123456789012/orders", "https://sqs.eu-west-1.amazonaws.com/123456789012/orders-dlq.fifo"]}`))

	// source-assert: 1
	if q[0].Name != "orders" {
		t.Fatal("queue normalization")
	}

	// source-assert: 2
	if q[0].FIFO {
		t.Fatal("queue normalization")
	}

	// source-assert: 3
	if q[1].Name != "orders-dlq.fifo" {
		t.Fatal("queue normalization")
	}

	// source-assert: 4
	if !q[1].FIFO {
		t.Fatal("queue normalization")
	}

	// source-assert: 5
	if len(NormalizeQueues(nil)) != 0 {
		t.Fatal("queue normalization")
	}

}

// Original source: crates/otto-aws/src/sqs.rs::attributes_normalize_with_redrive_policy; source case SHA256 3539f627837672bb6b1affbc76e5c3b3141b2c9863abfd2002adbbdddc54a38c.
func TestOriginalAWSCase092(t *testing.T) {
	a := NormalizeQueueAttributes(originalAWSJSON(t, `{"Attributes": {"QueueArn": "arn:aws:sqs:eu-west-1:123456789012:orders", "ApproximateNumberOfMessages": "12", "ApproximateNumberOfMessagesNotVisible": "3", "ApproximateNumberOfMessagesDelayed": "0", "RedrivePolicy": "{\"deadLetterTargetArn\":\"arn:aws:sqs:eu-west-1:123456789012:orders-dlq\",\"maxReceiveCount\":5}", "VisibilityTimeout": "30"}}`))

	// source-assert: 1
	if a.ApproxMessages != 12 {
		t.Fatal("queue attribute")
	}

	// source-assert: 2
	if a.ApproxNotVisible != 3 {
		t.Fatal("queue attribute")
	}

	// source-assert: 3
	if a.ApproxDelayed != 0 {
		t.Fatal("queue attribute")
	}

	// source-assert: 4
	if a.DLQTargetARN == nil || *a.DLQTargetARN != "arn:aws:sqs:eu-west-1:123456789012:orders-dlq" {
		t.Fatal("queue attribute")
	}

	// source-assert: 5
	if a.Attributes["VisibilityTimeout"] != "30" {
		t.Fatal("queue attribute")
	}

}

// Original source: crates/otto-aws/src/sqs.rs::messages_normalize; source case SHA256 83036bad60f24904379df4f1627ef8121c7ac4b6587897c87630d24f50ebed42.
func TestOriginalAWSCase093(t *testing.T) {
	m := NormalizeMessages(originalAWSJSON(t, `{"Messages": [{"MessageId": "m1", "ReceiptHandle": "rh", "MD5OfBody": "d41d8", "Body": "{\"a\":1}", "Attributes": {"SentTimestamp": "1700000000000"}, "MessageAttributes": {"k": {"StringValue": "v", "DataType": "String"}}}]}`))

	// source-assert: 1
	if len(m) != 1 {
		t.Fatal("message field")
	}

	// source-assert: 2
	if m[0].MessageID != "m1" {
		t.Fatal("message field")
	}

	// source-assert: 3
	if m[0].Body != `{"a":1}` {
		t.Fatal("message field")
	}

	// source-assert: 4
	if m[0].Attributes.(map[string]any)["SentTimestamp"] != "1700000000000" {
		t.Fatal("message field")
	}

	// source-assert: 5
	if m[0].MessageAttributes.(map[string]any)["k"].(map[string]any)["StringValue"] != "v" {
		t.Fatal("message field")
	}

	// source-assert: 6
	if len(NormalizeMessages(originalAWSJSON(t, `{}`))) != 0 {
		t.Fatal("message field")
	}

}

// Original source: crates/otto-aws/src/sqs.rs::validators; source case SHA256 6e77bf4264a8dc16e16605af593492b1696dfafe5003e1743d38a8bcb6a71b91.
func TestOriginalAWSCase094(t *testing.T) {

	// source-assert: 1
	if ValidateQueueURL("https://sqs.us-east-1.amazonaws.com/1/q") != nil {
		t.Fatal("queue validator")
	}

	// source-assert: 2
	if ValidateQueueURL("sqs.us-east-1.amazonaws.com/1/q") == nil {
		t.Fatal("queue validator")
	}

	// source-assert: 3
	if ValidateQueueURL("https://x y") == nil {
		t.Fatal("queue validator")
	}

	// source-assert: 4
	if ValidateQueueARN("arn:aws:sqs:us-east-1:1:q") != nil {
		t.Fatal("queue validator")
	}

	// source-assert: 5
	if ValidateQueueARN("q") == nil {
		t.Fatal("queue validator")
	}

	// source-assert: 6
	if QueueName("https://sqs.us-east-1.amazonaws.com/1/q/") != "q" {
		t.Fatal("queue validator")
	}

}
