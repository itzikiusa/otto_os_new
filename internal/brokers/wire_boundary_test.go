package brokers

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestTaggedEnumsRejectPositionalInput(t *testing.T) {
	for _, dst := range []any{new(StartPosition), new(OffsetResetMode), new(ReplaySelector)} {
		if e := json.Unmarshal([]byte(`["latest"]`), dst); e == nil {
			t.Fatalf("internally tagged enum accepted array: %T", dst)
		}
	}
}
func TestWireSourceDefaultsAndFlattenedOptions(t *testing.T) {
	var create CreateTopicReq
	if e := json.Unmarshal([]byte(`{"name":"n"}`), &create); e != nil || create.Partitions != 1 || create.ReplicationFactor != 1 || create.Configs == nil || create.Confirm {
		t.Fatal(create, e)
	}
	var consume ConsumeHTTPReq
	if e := json.Unmarshal([]byte(`{"limit":2,"preview":true,"start_offsets":[]}`), &consume); e != nil || consume.Req.Limit != 2 || !consume.Opts.Preview || consume.Opts.StartOffsets == nil || len(*consume.Opts.StartOffsets) != 0 {
		t.Fatal(consume, e)
	}
	if e := json.Unmarshal([]byte(`{"preview":true,"preview":false}`), &consume); e == nil {
		t.Fatal("duplicate flattened field")
	}
	if e := json.Unmarshal([]byte(`[]`), &consume); e == nil {
		t.Fatal("flattened struct must reject positional input")
	}
	var p ProduceReq
	if e := json.Unmarshal([]byte(`{"value":"v"}`), &p); e != nil || p.Headers == nil {
		t.Fatal(p, e)
	}
	if e := json.Unmarshal([]byte(`{"value":"v","headers":null}`), &p); e == nil {
		t.Fatal("Vec null")
	}
	var replay ReplayReq
	if e := json.Unmarshal([]byte(`{"source_topic":"s","target_topic":"t","selector":{"type":"offset_range","partition":-1,"from":-2,"to":-3},"transform":{"add_header":["k","v"]}}`), &replay); e != nil || replay.Selector.Partition != -1 || replay.Transform == nil || replay.Transform.AddHeader == nil || *replay.Transform.AddHeader != [2]string{"k", "v"} {
		t.Fatal(replay, e)
	}
	for _, raw := range []string{`{"add_header":["k"]}`, `{"add_header":["k","v","extra"]}`, `{"add_header":{"0":"k","1":"v"}}`} {
		var r ReplayTransform
		if e := json.Unmarshal([]byte(raw), &r); e == nil {
			t.Fatal(raw)
		}
	}
}
func TestWireUnknownIgnoredAnyVersusFlattenContent(t *testing.T) {
	var ordinary ProduceReq
	if e := json.Unmarshal([]byte(`{"value":"v","future":"\ud800"}`), &ordinary); e != nil {
		t.Fatal(e)
	}
	var flat ConsumeHTTPReq
	if e := json.Unmarshal([]byte(`{"future":"\ud800"}`), &flat); e == nil {
		t.Fatal("flatten Content must reject invalid unicode")
	}
	var r ProduceReq
	if e := json.Unmarshal([]byte(`{"value":"\ud800"}`), &r); e == nil {
		t.Fatal("known string Unicode")
	}
	var c BrokerCluster
	if e := json.Unmarshal([]byte(`{"id":"c","name":"n","bootstrap_servers":"b","security_protocol":"plaintext","has_sasl_password":false,"has_sr_password":false,"created_by":"u","created_at":"2016-12-31T23:59:60.123400+00:00"}`), &c); e != nil || !c.CreatedAt.LeapSecond() {
		t.Fatal(c, e)
	}
	c.Environment = "prod"
	if !c.IsWriteGuarded() {
		t.Fatal("prod")
	}
	b, e := json.Marshal(c)
	if e != nil || strings.Contains(string(b), `"ssh"`) || strings.Contains(string(b), `"section_id"`) || !strings.Contains(string(b), `"workspace_id":null`) {
		t.Fatal(string(b), e)
	}
}
func TestSourceModelFloatSerialization(t *testing.T) {
	for _, v := range []struct {
		value float64
		want  string
	}{{1, `{"name":"x","value":1.0}`}, {math.NaN(), `{"name":"x","value":null}`}, {math.Inf(1), `{"name":"x","value":null}`}, {math.Copysign(0, -1), `{"name":"x","value":-0.0}`}} {
		b, e := json.Marshal(NamedMetric{Name: "x", Value: v.value})
		if e != nil || string(b) != v.want {
			t.Fatal(string(b), e, v.want)
		}
	}
	one := 1.0
	b, e := json.Marshal(TopicStats{MessageCount: 1, MsgPerSec: &one})
	if e != nil || string(b) != `{"message_count":1,"cleanup_policy":null,"msg_per_sec":1.0}` {
		t.Fatal(string(b), e)
	}
}
func TestOverviewSourceOmittedOptionalMetrics(t *testing.T) {
	b, e := json.Marshal(ClusterOverview{Brokers: []BrokerNode{}})
	if e != nil || strings.Contains(string(b), "under_replicated_partitions") || strings.Contains(string(b), "leadership_imbalance") {
		t.Fatal(string(b), e)
	}
}
func TestNarrowIntegerDTOErrors(t *testing.T) {
	for _, v := range []struct{ raw, want string }{{`{"partition":1.0}`, "expected i32"}, {`{"partition":18446744073709551615}`, "expected i32"}, {`{"partition":[]}`, "expected i32"}} {
		var r ConsumeReq
		if e := json.Unmarshal([]byte(v.raw), &r); e == nil || !strings.Contains(e.Error(), v.want) {
			t.Fatal(v, e)
		}
	}
	var r UpsertClusterReq
	if e := json.Unmarshal([]byte(`{"name":"c","bootstrap_servers":"b","ssh":{"host":"h","port":1.0}}`), &r); e == nil || !strings.Contains(e.Error(), "expected u16") {
		t.Fatal(e)
	}
}
