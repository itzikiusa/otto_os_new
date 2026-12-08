package aws

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/aws/metrics"
	"otto/internal/chronotime"
	"reflect"
	"strings"
	"testing"
	"time"
)

func originalAWSCanonical(t *testing.T, v any) any {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return originalAWSJSON(t, string(b))
}

// Original source: crates/otto-aws/src/metrics.rs::query_json_shape; source case SHA256 b86667bab89529e5dfdacb00a45ab3b2112fa93cd1dff1e928443934ff756e28.
func TestOriginalAWSCase050(t *testing.T) {
	defs := metrics.Catalog(metrics.SQS, nil)
	arr := originalAWSCanonical(t, metrics.BuildQueries(metrics.SQS, defs, "orders.fifo", 300)).([]any)

	// source-assert: 1
	if len(arr) != len(defs) {
		t.Fatal("query count")
	}
	first := arr[0].(map[string]any)
	stat := first["MetricStat"].(map[string]any)
	metric := stat["Metric"].(map[string]any)
	dim := metric["Dimensions"].([]any)[0].(map[string]any)

	// source-assert: 2
	if first["Id"] != "messages_sent" {
		t.Fatal("metric query field")
	}

	// source-assert: 3
	if first["ReturnData"] != true {
		t.Fatal("metric query field")
	}

	// source-assert: 4
	if stat["Period"] != json.Number("300") {
		t.Fatal("metric query field")
	}

	// source-assert: 5
	if stat["Stat"] != "Sum" {
		t.Fatal("metric query field")
	}

	// source-assert: 6
	if metric["Namespace"] != "AWS/SQS" {
		t.Fatal("metric query field")
	}

	// source-assert: 7
	if metric["MetricName"] != "NumberOfMessagesSent" {
		t.Fatal("metric query field")
	}

	// source-assert: 8
	if dim["Name"] != "QueueName" {
		t.Fatal("metric query field")
	}

	// source-assert: 9
	if dim["Value"] != "orders.fifo" {
		t.Fatal("metric query field")
	}
	sizes := []map[string]any{}
	for _, q := range arr {
		q := q.(map[string]any)
		if q["MetricStat"].(map[string]any)["Metric"].(map[string]any)["MetricName"] == "SentMessageSize" {
			sizes = append(sizes, q)
		}
	}

	// source-assert: 10
	if len(sizes) != 2 {
		t.Fatal("duplicate metric stat count")
	}

	// source-assert: 11
	if sizes[0]["Id"] == sizes[1]["Id"] {
		t.Fatal("metric stat IDs collide")
	}
	e := originalAWSCanonical(t, metrics.BuildQueries(metrics.EC2, metrics.Catalog(metrics.EC2, nil), "i-0abc", 60)).([]any)
	r := originalAWSCanonical(t, metrics.BuildQueries(metrics.RDS, metrics.Catalog(metrics.RDS, nil), "db-1", 60)).([]any)

	// source-assert: 12
	if e[0].(map[string]any)["MetricStat"].(map[string]any)["Metric"].(map[string]any)["Dimensions"].([]any)[0].(map[string]any)["Name"] != "InstanceId" {
		t.Fatal("EC2 dimension")
	}

	// source-assert: 13
	if r[0].(map[string]any)["MetricStat"].(map[string]any)["Metric"].(map[string]any)["Dimensions"].([]any)[0].(map[string]any)["Name"] != "DBInstanceIdentifier" {
		t.Fatal("RDS dimension")
	}

	// source-assert: 14
	if r[0].(map[string]any)["MetricStat"].(map[string]any)["Metric"].(map[string]any)["Namespace"] != "AWS/RDS" {
		t.Fatal("RDS namespace")
	}

}

// Original source: crates/otto-aws/src/metrics.rs::ec2_credit_metrics_only_for_burstable; source case SHA256 914dd90cebe27b7d89305f5c747e2abfd439ae9d523268db1fd27ade62b9bd3f.
func TestOriginalAWSCase051(t *testing.T) {

	// source-assert: 1
	if !metrics.IsBurstable(ptr("t3.medium")) {
		t.Fatal("burst classifier")
	}

	// source-assert: 2
	if !metrics.IsBurstable(ptr("t4g.nano")) {
		t.Fatal("burst classifier")
	}

	// source-assert: 3
	if metrics.IsBurstable(ptr("m5.large")) {
		t.Fatal("burst classifier")
	}

	// source-assert: 4
	if metrics.IsBurstable(nil) {
		t.Fatal("burst classifier")
	}
	all := metrics.Catalog(metrics.EC2, nil)
	hasCredit := func(defs []metrics.MetricDef) bool {
		for _, d := range defs {
			if d.ID == "cpu_credit_balance" {
				return true
			}
		}
		return false
	}

	// source-assert: 5
	if !hasCredit(all) {
		t.Fatal("unfiltered credit metric")
	}
	t3 := metrics.Catalog(metrics.EC2, ptr("t3a.small"))

	// source-assert: 6
	if !hasCredit(t3) {
		t.Fatal("burstable credit metric")
	}
	m5 := metrics.Catalog(metrics.EC2, ptr("m5.large"))
	hasPrefix := false
	for _, d := range m5 {
		if strings.HasPrefix(d.Metric, "CPUCredit") {
			hasPrefix = true
		}
	}

	// source-assert: 7
	if hasPrefix {
		t.Fatal("nonburstable credit metrics")
	}

	// source-assert: 8
	if len(m5) != len(all)-2 {
		t.Fatal("filtered credit count")
	}

}

// Original source: crates/otto-aws/src/metrics.rs::period_from_range_rules; source case SHA256 5f2fb8ebd7be320f173f81ea85b8687f47d3bf11297be2b1b9909306a325637b.
func TestOriginalAWSCase052(t *testing.T) {

	// source-assert: 1
	if metrics.PeriodFor(metrics.H1) != 60 {
		t.Fatal("range period")
	}

	// source-assert: 2
	if metrics.PeriodFor(metrics.H6) != 300 {
		t.Fatal("range period")
	}

	// source-assert: 3
	if metrics.PeriodFor(metrics.H24) != 300 {
		t.Fatal("range period")
	}

	// source-assert: 4
	if metrics.PeriodFor(metrics.D7) != 3600 {
		t.Fatal("range period")
	}

	// source-assert: 5
	if metrics.PeriodFor(metrics.D30) != 3600 {
		t.Fatal("range period")
	}

	// source-assert: 6
	if metrics.MinPeriodForAge(chronotime.DeltaFromDuration(1*24*time.Hour)) != 60 {
		t.Fatal("retention period")
	}

	// source-assert: 7
	if metrics.MinPeriodForAge(chronotime.DeltaFromDuration(16*24*time.Hour)) != 300 {
		t.Fatal("retention period")
	}

	// source-assert: 8
	if metrics.MinPeriodForAge(chronotime.DeltaFromDuration(64*24*time.Hour)) != 3600 {
		t.Fatal("retention period")
	}
	for _, r := range []string{"1h", "6h", "24h", "7d", "30d"} {
		parsed, ok := metrics.ParseRange(r)

		// source-assert: 9
		if !ok || parsed.String() != r {
			t.Fatal("range roundtrip")
		}
	}
	_, ok := metrics.ParseRange("2h")

	// source-assert: 10
	if ok {
		t.Fatal("invalid range accepted")
	}
	wire, e := json.Marshal(metrics.D7)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 11
	if string(wire) != `"7d"` {
		t.Fatal("range serialized value")
	}

}

// Original source: crates/otto-aws/src/metrics.rs::resolve_validates_shape; source case SHA256 b92ac8df95a89adc8e3f5bb1eb09cc230651f50ce1b9c1cec0b20d1e64853eb1.
func TestOriginalAWSCase053(t *testing.T) {
	ns, r, e := metrics.Resolve(metrics.Query{Namespace: "AWS/SQS", DimName: ptr("QueueName"), DimValue: "orders", Range: ptr("6h")})
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 1
	if ns != metrics.SQS || r != metrics.H6 {
		t.Fatal("resolved SQS shape")
	}
	ns, r, e = metrics.Resolve(metrics.Query{Namespace: "AWS/EC2", DimValue: "i-0abc123456789def0"})
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 2
	if ns != metrics.EC2 || r != metrics.H1 {
		t.Fatal("default range")
	}
	_, _, e = metrics.Resolve(metrics.Query{Namespace: "AWS/Lambda", DimValue: "fn"})

	// source-assert: 3
	if e == nil {
		t.Fatal("unknown namespace")
	}
	_, _, e = metrics.Resolve(metrics.Query{Namespace: "AWS/RDS", DimName: ptr("InstanceId"), DimValue: "db"})

	// source-assert: 4
	if e == nil {
		t.Fatal("wrong dimension")
	}
	for _, bad := range []string{"", "a b", "x;rm", "../etc", "--profile"} {

		// source-assert: 5
		if metrics.ValidateDimensionValue(bad) == nil {
			t.Fatal("invalid dimension value")
		}
	}

	// source-assert: 6
	if metrics.ValidateDimensionValue("orders-dlq.fifo") != nil {
		t.Fatal("valid queue dimension")
	}

	// source-assert: 7
	if metrics.ValidateDimensionValue("i-0abc123456789def0") != nil {
		t.Fatal("valid EC2 dimension")
	}

}

// Original source: crates/otto-aws/src/metrics.rs::parses_sample_into_sorted_series_with_stats; source case SHA256 8cbec66601b8328599e523c1f119551ed17226cc9939b8b909cd6615e8b3bebb.
func TestOriginalAWSCase054(t *testing.T) {
	raw, e := os.ReadFile("testdata/testdata/get-metric-data.json")
	if e != nil {
		t.Fatal(e)
	}
	v := originalAWSJSON(t, string(raw))
	defs := metrics.Catalog(metrics.SQS, nil)
	start := ct(t, "2024-06-01T10:00:00Z")
	end := ct(t, "2024-06-01T10:05:00Z")
	series := metrics.ParseResults(v, defs, start, end, 60)

	// source-assert: 1
	if len(series) != len(defs) {
		t.Fatal("series count")
	}
	find := func(id string) metrics.Series {
		t.Helper()
		for _, s := range series {
			if s.ID == id {
				return s
			}
		}
		t.Fatal("missing series", id)
		return metrics.Series{}
	}
	sent := find("messages_sent")

	// source-assert: 2
	if sent.Metric != "NumberOfMessagesSent" {
		t.Fatal("sent series metadata")
	}

	// source-assert: 3
	if sent.Stat != "Sum" {
		t.Fatal("sent series metadata")
	}

	// source-assert: 4
	if sent.Unit != metrics.Count {
		t.Fatal("sent series metadata")
	}

	// source-assert: 5
	if len(sent.Points) != 6 {
		t.Fatal("sent series metadata")
	}
	sorted := true
	vals := []*float64{}
	for i, p := range sent.Points {
		vals = append(vals, p.V)
		if i > 0 && !sent.Points[i-1].T.Before(p.T) {
			sorted = false
		}
	}

	// source-assert: 6
	if !sorted {
		t.Fatal("series time order")
	}

	// source-assert: 7
	if !reflect.DeepEqual(vals, []*float64{ptr(12.0), ptr(3.0), ptr(7.0), nil, ptr(20.0), nil}) {
		t.Fatal("dense values")
	}

	// source-assert: 8
	if sent.Current == nil || *sent.Current != 20 {
		t.Fatal("series statistic")
	}

	// source-assert: 9
	if sent.Min == nil || *sent.Min != 3 {
		t.Fatal("series statistic")
	}

	// source-assert: 10
	if sent.Max == nil || *sent.Max != 20 {
		t.Fatal("series statistic")
	}

	// source-assert: 11
	if sent.Sum == nil || *sent.Sum != 42 {
		t.Fatal("series statistic")
	}

	// source-assert: 12
	if sent.Avg == nil || *sent.Avg != 10.5 {
		t.Fatal("series statistic")
	}
	age := find("oldest_message_age")
	allNull := func(points []metrics.Point) bool {
		for _, p := range points {
			if p.V != nil {
				return false
			}
		}
		return true
	}

	// source-assert: 13
	if len(age.Points) != 6 {
		t.Fatal("empty series grid")
	}

	// source-assert: 14
	if !allNull(age.Points) {
		t.Fatal("empty metric must have null cells")
	}

	// source-assert: 15
	if age.Current != nil {
		t.Fatal("empty current")
	}

	// source-assert: 16
	if age.Sum != nil {
		t.Fatal("empty sum")
	}
	delayed := find("messages_delayed")

	// source-assert: 17
	if !allNull(delayed.Points) {
		t.Fatal("missing metric null cells")
	}
	recv := find("messages_received")
	offgrid := false
	for _, p := range recv.Points {
		if strings.HasPrefix(p.T.RFC3339(), "2024-06-01T10:02:30") && p.V != nil && *p.V == 5 {
			offgrid = true
		}
	}

	// source-assert: 18
	if !offgrid {
		t.Fatal("off-grid point lost")
	}
	j := originalAWSWire(t, sent)

	// source-assert: 19
	if j["unit"] != "count" {
		t.Fatal("wire unit")
	}

	// source-assert: 20
	if j["points"].([]any)[3].(map[string]any)["v"] != nil {
		t.Fatal("wire null cell")
	}

	// source-assert: 21
	if !strings.HasPrefix(j["points"].([]any)[0].(map[string]any)["t"].(string), "2024-06-01T10:00:00") {
		t.Fatal("wire time")
	}

}

// Original source: crates/otto-aws/src/metrics.rs::cache_round_trip_and_ttl_key; source case SHA256 3349beb769b0637fc145ea6023c8b7a1ff6a103817b311388df5b3e238f3a320.
func TestOriginalAWSCase055(t *testing.T) {
	s, root, _, _ := serviceFixture(t)
	ctx := context.Background()
	a, e := s.Create(ctx, root.ID, UpsertAccountRequest{Name: ptr("metrics"), AuthMode: ptr(AccessKeys), AccessKeyID: ptr("A"), SecretAccessKey: ptr("private")})
	if e != nil {
		t.Fatal(e)
	}
	row, e := s.Repo.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	q := metrics.Query{Namespace: "AWS/EC2", DimValue: "i-0abc123456789def0", Range: ptr("1h"), Region: ptr("eu-west-1")}
	key := strings.Join([]string{a.ID, "eu-west-1", "AWS/EC2", q.DimValue, "1h", ""}, "|")
	s.mu.Lock()
	_, exists := s.metricCache[key]
	s.mu.Unlock()

	// source-assert: 1
	if exists {
		t.Fatal("initial cache entry exists")
	}
	first, e := s.GetMetrics(ctx, row, q)
	if e != nil {
		t.Fatal(e)
	}
	before := s.CLIStats().SpawnedTotal
	second, e := s.GetMetrics(ctx, row, q)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 2
	if !reflect.DeepEqual(first, second) || s.CLIStats().SpawnedTotal != before {
		t.Fatal("cache roundtrip or hit count")
	}
	other := q
	other.Range = ptr("7d")
	_, e = s.GetMetrics(ctx, row, other)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 3
	if s.CLIStats().SpawnedTotal != before+1 {
		t.Fatal("range cache key collision")
	}
	other = q
	other.Region = ptr("us-east-1")
	_, e = s.GetMetrics(ctx, row, other)
	if e != nil {
		t.Fatal(e)
	}

	// source-assert: 4
	if s.CLIStats().SpawnedTotal != before+2 {
		t.Fatal("region cache key collision")
	}
	s.mu.Lock()
	clear(s.metricCache)
	_, exists = s.metricCache[key]
	s.mu.Unlock()

	// source-assert: 5
	if exists {
		t.Fatal("cleared cache entry exists")
	}

}
