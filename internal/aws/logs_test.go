package aws

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSourceLogsNormalizeAndInsightsAlignment(t *testing.T) {
	v, _ := ParseStdout(`{"logGroups":[{"logGroupName":"/aws/eks/prod/cluster","creationTime":1700000000000,"retentionInDays":30,"storedBytes":1234},{"nope":1}],"NextToken":"tok"}`)
	g := NormalizeLogGroups(v)
	if len(g.Groups) != 1 || g.Groups[0].RetentionDays == nil || *g.Groups[0].RetentionDays != 30 || g.NextToken == nil {
		t.Fatal(g)
	}
	v, _ = ParseStdout(`{"logStreams":[{"logStreamName":"s","lastEventTimestamp":5,"firstEventTimestamp":1}]}`)
	st := NormalizeLogStreams(v)
	if len(st.Streams) != 1 || st.Streams[0].LastEventMS == nil || *st.Streams[0].LastEventMS != 5 {
		t.Fatal(st)
	}
	v, _ = ParseStdout(`{"events":[{"logStreamName":"s1","timestamp":10,"message":"hello\n","ingestionTime":11,"eventId":"e1"},{"logStreamName":"s2","timestamp":12,"message":"x"},{"message":"no ts"}],"NextToken":""}`)
	events := NormalizeLogEvents(v)
	if len(events.Events) != 2 || events.Events[1].ID != "s2:12" || events.NextToken != nil {
		t.Fatal(events)
	}
	v, _ = ParseStdout(`{"status":"Complete","results":[[{"field":"@timestamp","value":"now"},{"field":"@message","value":"boom"},{"field":"@ptr","value":"private"}],[{"field":"@message","value":"ok"},{"field":"level","value":"info"}]],"statistics":{"recordsMatched":2.0,"recordsScanned":10.0,"bytesScanned":512.0}}`)
	insights := NormalizeInsights(v)
	if !insights.Done || len(insights.Result.Columns) != 3 || insights.Result.Rows[1][0] != nil || insights.Result.Rows[1][1] != "ok" || insights.Result.Stats.BytesRead == nil || *insights.Result.Stats.BytesRead != 512 {
		t.Fatal(insights)
	}
}
func TestSourceLogsValidationExplainsFix(t *testing.T) {
	if e := ValidateLogGroup("/aws/lambda/my-fn"); e != nil {
		t.Fatal(e)
	}
	for _, g := range []string{"", "bad group"} {
		if ValidateLogGroup(g) == nil {
			t.Fatal(g)
		}
	}
	if s, e := ParseLogStreams(ptr("a, b,,c")); e != nil || len(s) != 3 {
		t.Fatal(s, e)
	}
	if _, e := ParseLogStreams(ptr("a:b")); e == nil {
		t.Fatal("colon stream")
	}
	if _, e := ParseLogStreams(ptr(strings.Repeat("a,", 101))); e == nil {
		t.Fatal("stream cap")
	}
	req := InsightsRequest{Groups: []string{"/g"}, Query: "fields @message", End: 60000}
	if e := ValidateInsights(req); e != nil {
		t.Fatal(e)
	}
	req.Groups = nil
	if e := ValidateInsights(req); e == nil || !strings.Contains(e.Error(), "at least one") {
		t.Fatal(e)
	}
	req.Groups = []string{"/g"}
	req.End = InsightsMaxRangeMS + 1
	if e := ValidateInsights(req); e == nil || !strings.Contains(e.Error(), "31 days") {
		t.Fatal(e)
	}
	if ValidateInsightsQueryID("x y") == nil {
		t.Fatal("bad queryid")
	}
}
func TestSourceLogsRealCLIAndNativePageOrigin(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("keys"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	bin, _ := s.binary()
	script := `#!/bin/sh
case "$2" in
 describe-log-groups) printf '{"logGroups":[{"logGroupName":"/g"}]}' ;;
 describe-log-streams) printf '{"logStreams":[{"logStreamName":"s"}]}' ;;
 filter-log-events) printf '{"events":[{"timestamp":1,"message":"cli"}]}' ;;
 start-query) printf '{"queryId":"q-1"}' ;;
 get-query-results) printf '{"status":"Complete","results":[]}' ;;
 *) printf '{}' ;;
esac
`
	if e := os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	if g, e := s.LogGroups(ctx, row, LogGroupsQuery{}); e != nil || len(g.Groups) != 1 {
		t.Fatal(g, e)
	}
	if v, e := s.LogStreams(ctx, row, LogStreamsQuery{Group: "/g"}); e != nil || len(v.Streams) != 1 {
		t.Fatal(v, e)
	}
	if q, e := s.StartInsights(ctx, row, InsightsRequest{Groups: []string{"/g"}, Query: "fields @message", End: 60000}, nil); e != nil || q.QueryID != "q-1" {
		t.Fatal(q, e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), "FilterLogEvents") {
			io.WriteString(w, `{"events":[{"timestamp":1,"message":"native"}]}`)
		} else {
			io.WriteString(w, `{"status":"Complete","results":[]}`)
		}
	}))
	defer server.Close()
	s.native = NewNativeClient(NativeOptions{Endpoint: server.URL})
	before := s.runner.Stats().SpawnedTotal
	if v, e := s.FilterLogEvents(ctx, row, LogEventsQuery{Group: "/g"}); e != nil || len(v.Events) != 1 || v.Events[0].Message != "native" {
		t.Fatal(v, e)
	}
	if v, e := s.InsightsResults(ctx, row, "q-1", nil); e != nil || !v.Done {
		t.Fatal(v, e)
	}
	if s.runner.Stats().SpawnedTotal != before {
		t.Fatal("native logs spawned")
	}
	if v, e := s.FilterLogEvents(ctx, row, LogEventsQuery{Group: "/g", Token: ptr("cli-token")}); e != nil || len(v.Events) != 1 || v.Events[0].Message != "cli" {
		t.Fatal(v, e)
	}
	s.native = NewNativeClient(NativeOptions{Mode: NativeOff})
	if _, e := s.FilterLogEvents(ctx, row, LogEventsQuery{Group: "/g", Token: ptr("n1:token")}); e == nil || !strings.Contains(e.Error(), "page token has expired") {
		t.Fatal(e)
	}
	if e := s.StopInsights(ctx, row, "q-1", nil); e != nil {
		t.Fatal(e)
	}
}
