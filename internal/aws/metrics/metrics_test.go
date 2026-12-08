package metrics

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"otto/internal/access"
	"otto/internal/chronotime"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func ts(t *testing.T, s string) chronotime.Time {
	t.Helper()
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func delta(t *testing.T, seconds int64, nanos uint32) chronotime.Delta {
	t.Helper()
	v, e := chronotime.NewDelta(seconds, nanos)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func sample(t *testing.T) any {
	t.Helper()
	raw, e := os.ReadFile("testdata/get-metric-data.json")
	if e != nil {
		t.Fatal(e)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if e = d.Decode(&v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestSourceCatalogIDsAndEveryDefinition(t *testing.T) {
	raw, e := os.ReadFile("testdata/catalogs.json")
	if e != nil {
		t.Fatal(e)
	}
	var expected map[string][]MetricDef
	if e = json.Unmarshal(raw, &expected); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		key     string
		ns      Namespace
		dim     string
		feature access.Feature
		count   int
	}{{"SQS", SQS, "QueueName", access.AwsSqs, 10}, {"EC2", EC2, "InstanceId", access.AwsEc2, 12}, {"RDS", RDS, "DBInstanceIdentifier", access.AwsRds, 15}} {
		defs := Catalog(c.ns, nil)
		if len(defs) != c.count || !reflect.DeepEqual(defs, expected[c.key]) {
			t.Fatal(c.key, defs, expected[c.key])
		}
		if c.ns.Dimension() != c.dim || c.ns.Feature() != c.feature {
			t.Fatal(c.ns, c.ns.Dimension(), c.ns.Feature())
		}
		parsed, ok := ParseNamespace(c.ns.String())
		if !ok || parsed != c.ns {
			t.Fatal(c.ns)
		}
		ids := map[string]bool{}
		for _, d := range defs {
			if !regexp.MustCompile(`^[a-z][a-zA-Z0-9_]*$`).MatchString(d.ID) || ids[d.ID] {
				t.Fatal(d.ID)
			}
			ids[d.ID] = true
		}
		defs[0].Label = "changed fixture"
		if Catalog(c.ns, nil)[0].Label == "changed fixture" {
			t.Fatal("mutable exported catalog aliases")
		}
	}
	if _, ok := ParseNamespace("aws/sqs"); ok {
		t.Fatal("case-insensitive source namespace")
	}
}
func TestSourceBurstFamilies(t *testing.T) {
	for _, c := range []struct {
		kind           *string
		burst, credits bool
	}{{nil, false, true}, {ptr("t3.medium"), true, true}, {ptr("t4g.nano"), true, true}, {ptr("t3a.small"), true, true}, {ptr("t2"), true, true}, {ptr("m5.large"), false, false}, {ptr("T3.small"), false, false}, {ptr(" t3.small"), false, false}, {ptr(""), false, false}} {
		if IsBurstable(c.kind) != c.burst {
			t.Fatal(c)
		}
		n := 0
		for _, d := range Catalog(EC2, c.kind) {
			if strings.HasPrefix(d.Metric, "CPUCredit") {
				n++
			}
		}
		if c.credits && n != 2 || !c.credits && n != 0 {
			t.Fatal(c, n)
		}
	}
}
func TestSourceQueryShapeAndCommandArgs(t *testing.T) {
	queries := BuildQueries(SQS, Catalog(SQS, nil), "orders.fifo", 300).([]any)
	first := queries[0].(map[string]any)
	stat := first["MetricStat"].(map[string]any)
	metric := stat["Metric"].(map[string]any)
	dims := metric["Dimensions"].([]any)
	if first["Id"] != "messages_sent" || first["ReturnData"] != true || stat["Period"] != uint32(300) || stat["Stat"] != "Sum" || metric["Namespace"] != "AWS/SQS" || metric["MetricName"] != "NumberOfMessagesSent" || dims[0].(map[string]any)["Name"] != "QueueName" || dims[0].(map[string]any)["Value"] != "orders.fifo" {
		t.Fatal(first)
	}
	ids := []string{}
	for _, q := range queries {
		v := q.(map[string]any)
		if v["MetricStat"].(map[string]any)["Metric"].(map[string]any)["MetricName"] == "SentMessageSize" {
			ids = append(ids, v["Id"].(string))
		}
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatal(ids)
	}
	for _, ns := range []Namespace{EC2, RDS} {
		q := BuildQueries(ns, Catalog(ns, nil), "fixture", 60).([]any)[0].(map[string]any)
		m := q["MetricStat"].(map[string]any)["Metric"].(map[string]any)
		if m["Dimensions"].([]any)[0].(map[string]any)["Name"] != ns.Dimension() {
			t.Fatal(m)
		}
	}
	got := CommandArgs("/tmp/fixture space.json", ts(t, "2024-01-01T00:00:00.125Z"), ts(t, "2024-01-01T01:00:00Z"))
	want := []string{"cloudwatch", "get-metric-data", "--metric-data-queries", "file:///tmp/fixture space.json", "--start-time", "2024-01-01T00:00:00Z", "--end-time", "2024-01-01T01:00:00Z", "--scan-by", "TimestampAscending"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
func TestSourceRangesRetentionAndEpochAlignment(t *testing.T) {
	for _, c := range []struct {
		r      Range
		sec    int64
		period uint32
	}{{H1, 3600, 60}, {H6, 21600, 300}, {H24, 86400, 300}, {D7, 604800, 3600}, {D30, 2592000, 3600}} {
		parsed, ok := ParseRange(c.r.String())
		if !ok || parsed != c.r || c.r.Duration().NumSeconds() != c.sec || PeriodFor(c.r) != c.period {
			t.Fatal(c)
		}
		raw, e := json.Marshal(c.r)
		if e != nil || string(raw) != `"`+c.r.String()+`"` {
			t.Fatal(string(raw), e)
		}
	}
	if _, ok := ParseRange("2h"); ok {
		t.Fatal("unsupported range")
	}
	for _, c := range []struct {
		sec    int64
		ns     uint32
		period uint32
	}{{-1, 0, 60}, {15 * 86400, 0, 60}, {15 * 86400, 1, 300}, {63 * 86400, 0, 300}, {63 * 86400, 1, 3600}} {
		if got := MinPeriodForAge(delta(t, c.sec, c.ns)); got != c.period {
			t.Fatal(c, got)
		}
	}
	if got := Align(ts(t, "1969-12-31T23:59:59.500Z"), 60); got.RFC3339() != "1969-12-31T23:59:00+00:00" {
		t.Fatal(got)
	}
}
func TestSourceResolveErrorsAndByteBoundedDimension(t *testing.T) {
	ns, r, e := Resolve(Query{Namespace: "AWS/SQS", DimName: ptr("QueueName"), DimValue: "orders", Range: ptr("6h")})
	if e != nil || ns != SQS || r != H6 {
		t.Fatal(ns, r, e)
	}
	_, r, e = Resolve(Query{Namespace: "AWS/EC2", DimValue: "i-0abc"})
	if e != nil || r != H1 {
		t.Fatal(r, e)
	}
	for _, c := range []struct {
		q       Query
		message string
	}{{Query{Namespace: "AWS/Lambda", DimValue: "fn"}, "unknown namespace 'AWS/Lambda' (AWS/SQS, AWS/EC2 or AWS/RDS)"}, {Query{Namespace: "AWS/RDS", DimName: ptr("InstanceId"), DimValue: "db"}, "dim_name for AWS/RDS must be DBInstanceIdentifier"}, {Query{Namespace: "AWS/EC2", DimValue: "bad value", Range: ptr("2h")}, "invalid dimension value 'bad value'"}, {Query{Namespace: "AWS/EC2", DimValue: "i-x", Range: ptr("2h")}, "unknown range '2h' (1h|6h|24h|7d|30d)"}} {
		if _, _, e := Resolve(c.q); e == nil || e.Error() != "invalid: "+c.message {
			t.Fatal(c, e)
		}
	}
	for _, bad := range []string{"", "a b", "x;rm", "../etc", "--profile", "é", strings.Repeat("a", 257)} {
		if ValidateDimensionValue(bad) == nil {
			t.Fatal(bad)
		}
	}
	for _, ok := range []string{"orders-dlq.fifo", "i-0abc123456789def0", strings.Repeat("a", 256)} {
		if e := ValidateDimensionValue(ok); e != nil {
			t.Fatal(e)
		}
	}
}
func TestSourceSampleDenseGridSortedStatsAndWire(t *testing.T) {
	defs := Catalog(SQS, nil)
	start := ts(t, "2024-06-01T10:00:00Z")
	end := ts(t, "2024-06-01T10:05:00Z")
	series := ParseResults(sample(t), defs, start, end, 60)
	if len(series) != len(defs) {
		t.Fatal(len(series))
	}
	sent := series[0]
	want := []*float64{ptr(12.0), ptr(3.0), ptr(7.0), nil, ptr(20.0), nil}
	for i, p := range sent.Points {
		if i > 0 && !sent.Points[i-1].T.Before(p.T) {
			t.Fatal("unsorted", p)
		}
		if !reflect.DeepEqual(p.V, want[i]) {
			t.Fatal(i, p.V, want[i])
		}
	}
	if len(sent.Points) != 6 || *sent.Current != 20 || *sent.Min != 3 || *sent.Max != 20 || *sent.Sum != 42 || *sent.Avg != 10.5 {
		t.Fatal(sent)
	}
	for _, s := range series {
		if s.ID == "oldest_message_age" || s.ID == "messages_delayed" {
			if s.Current != nil || s.Sum != nil || len(s.Points) != 6 {
				t.Fatal(s)
			}
		}
	}
	recv := series[1]
	if len(recv.Points) != 7 || recv.Points[3].T.RFC3339() != "2024-06-01T10:02:30+00:00" || *recv.Points[3].V != 5 {
		t.Fatal(recv)
	}
	raw, e := json.Marshal(sent)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(raw, []byte(`"unit":"count"`)) || !bytes.Contains(raw, []byte(`"v":null`)) || !bytes.Contains(raw, []byte(`"t":"2024-06-01T10:00:00Z"`)) {
		t.Fatal(string(raw))
	}
}
func TestSourceDuplicatesOffGridAndMalformedPairs(t *testing.T) {
	defs := Catalog(SQS, nil)[:1]
	start := ts(t, "2024-01-01T00:00:30Z")
	end := ts(t, "2024-01-01T00:02:00Z")
	v := map[string]any{"MetricDataResults": []any{map[string]any{"Id": "messages_sent", "Timestamps": []any{"2023-12-31T23:59:59Z", "2024-01-01T01:01:00+01:00", "bad", 123, "2024-01-01T00:03:00Z"}, "Values": []any{json.Number("2"), json.Number("4"), json.Number("8"), json.Number("9"), json.Number("6")}}, map[string]any{"Id": "messages_sent", "Timestamps": []any{"2024-01-01T00:01:00Z", "2024-01-01T00:02:00Z"}, "Values": []any{json.Number("999"), "not number"}}, map[string]any{"Id": 1}}}
	got := ParseResults(v, defs, start, end, 60)[0]
	if len(got.Points) != 5 || *got.Points[0].V != 2 || got.Points[1].V != nil || *got.Points[2].V != 4 || got.Points[3].V != nil || *got.Points[4].V != 6 || *got.Sum != 12 {
		t.Fatal(got)
	}
}
func TestSourceUnitEnumsAndNonfiniteSerialization(t *testing.T) {
	for _, u := range []Unit{Count, Bytes, Percent, Seconds, Ms, CountPerSec, BytesPerSec} {
		raw, e := json.Marshal(u)
		if e != nil {
			t.Fatal(e)
		}
		var out Unit
		if e = json.Unmarshal(raw, &out); e != nil || out != u {
			t.Fatal(u, e)
		}
		if e = json.Unmarshal([]byte(`{"`+string(u)+`":null}`), &out); e != nil || out != u {
			t.Fatal("derived unit map", u, e)
		}
	}
	var u Unit
	if json.Unmarshal([]byte(`"COUNT"`), &u) == nil {
		t.Fatal("unknown unit accepted")
	}
	v := Series{ID: "overflow", Unit: Count, Points: []Point{{T: ts(t, "2024-01-01T00:00:00Z"), V: ptr(math.Inf(1))}}, Sum: ptr(math.Inf(1))}
	raw, e := json.Marshal(v)
	if e != nil || !bytes.Contains(raw, []byte(`"sum":null`)) || !bytes.Contains(raw, []byte(`"v":null`)) {
		t.Fatal(string(raw), e)
	}
}

func TestSourceQueryDeserializeRequirementsAndNullableOptions(t *testing.T) {
	var q Query
	for _, bad := range []string{`{}`, `{"namespace":"AWS/SQS"}`, `{"namespace":null,"dim_value":"q"}`, `{"namespace":"AWS/SQS","dim_value":"\ud800"}`, `{"namespace":"AWS/SQS","namespace":"AWS/EC2","dim_value":"q"}`} {
		if e := json.Unmarshal([]byte(bad), &q); e == nil {
			t.Fatal("source request shape accepted", bad)
		}
	}
	raw := `{"namespace":"AWS/SQS","dim_name":null,"dim_value":"q","range":null}`
	if e := json.Unmarshal([]byte(raw), &q); e != nil || q.Namespace != "AWS/SQS" || q.DimName != nil || q.Range != nil {
		t.Fatal(q, e)
	}
	if e := json.Unmarshal([]byte(`["AWS/SQS",null,"q",null,null,null]`), &q); e != nil || q.DimValue != "q" {
		t.Fatal("source positional struct", q, e)
	}
}
func TestSourceNegativeZeroAndOverflowStats(t *testing.T) {
	defs := Catalog(SQS, nil)[:1]
	start := ts(t, "2024-01-01T00:00:00Z")
	end := ts(t, "2024-01-01T00:01:00Z")
	input := func(values []any) any {
		return map[string]any{"MetricDataResults": []any{map[string]any{"Id": "messages_sent", "Timestamps": []any{start.RFC3339(), end.RFC3339()}, "Values": values}}}
	}
	zero := ParseResults(input([]any{json.Number("-0.0")}), defs, start, end, 60)[0]
	if zero.Sum == nil || !math.Signbit(*zero.Sum) {
		t.Fatal("Rust f64 Sum uses negative-zero identity", zero.Sum)
	}
	overflow := ParseResults(input([]any{json.Number("1e308"), json.Number("1e308")}), defs, start, end, 60)[0]
	raw, e := json.Marshal(overflow)
	if e != nil || !bytes.Contains(raw, []byte(`"sum":null`)) || !bytes.Contains(raw, []byte(`"avg":null`)) {
		t.Fatal(string(raw), e)
	}
}

func TestSourceDTORequiredFieldsCaseDuplicatesAndTupleShapes(t *testing.T) {
	for _, raw := range []string{`{}`, `{"T":"2024-01-01T00:00:00Z","v":null}`, `{"t":"2024-01-01T00:00:00Z","t":"2024-01-01T00:00:01Z","v":null}`} {
		var p Point
		if e := json.Unmarshal([]byte(raw), &p); e == nil {
			t.Fatal("Point accepted source-invalid shape", raw)
		}
	}
	var p Point
	if e := json.Unmarshal([]byte(`["2024-01-01T00:00:00Z",null]`), &p); e != nil {
		t.Fatal("source tuple Point rejected", e)
	}
	var s Series
	if e := json.Unmarshal([]byte(`{"id":"a","metric":"M","stat":"Sum","label":"L","points":[]}`), &s); e == nil {
		t.Fatal("Series missing unit accepted")
	}
	for _, raw := range []string{`{}`, `{"namespace":"AWS/SQS","dim_name":"QueueName","dim_value":"q","range":"1h","period_seconds":60,"start":"2024-01-01T00:00:00Z","end":"2024-01-01T01:00:00Z","series":null}`} {
		var r Response
		if e := json.Unmarshal([]byte(raw), &r); e == nil {
			t.Fatal("Response accepted source-invalid shape", raw)
		}
	}
	var r Response
	raw := `["AWS/SQS","QueueName","q",{"1h":null},60,"2024-01-01T00:00:00Z","2024-01-01T01:00:00Z",[]]`
	if e := json.Unmarshal([]byte(raw), &r); e != nil || r.Range != H1 || r.Series == nil {
		t.Fatal("source tuple response", r, e)
	}
}

func TestSourceResponsePeriodRejectsNull(t *testing.T) {
	raw := `{"namespace":"AWS/SQS","dim_name":"QueueName","dim_value":"q","range":"1h","period_seconds":null,"start":"2024-01-01T00:00:00Z","end":"2024-01-01T01:00:00Z","series":[]}`
	var r Response
	if e := json.Unmarshal([]byte(raw), &r); e == nil {
		t.Fatal("source u32 null accepted")
	}
}

func TestSourceSummaryValuesDoNotAliasReturnedPointCells(t *testing.T) {
	series := ParseResults(sample(t), Catalog(SQS, nil), ts(t, "2024-06-01T10:00:00Z"), ts(t, "2024-06-01T10:05:00Z"), 60)
	*series[0].Points[4].V = 999
	if *series[0].Current != 20 {
		t.Fatal("source copied Stats current aliases point", *series[0].Current)
	}
}
