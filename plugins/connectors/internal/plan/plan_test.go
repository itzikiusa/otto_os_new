package plan

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRustPlanFixtures(t *testing.T) {
	// Parity with crates/otto-dbviewer/src/plan.rs in itzikiusa/claude_ade.
	cases := []struct {
		name   string
		engine string
		input  string
		root   string
	}{
		{
			name: "mysql full scan and filesort", engine: "mysql",
			input: `{"query_block":{"select_id":1,"ordering_operation":{"using_filesort":true,"table":{"table_name":"orders","access_type":"ALL","rows_examined_per_scan":1000,"rows_produced_per_join":1000,"attached_condition":"(orders.total > 10)"}}}}`,
			root:  `{"op":"query_block","warnings":["Using filesort"],"children":[{"op":"ALL","object":"orders","est_rows":1000,"detail":"(orders.total > 10)","warnings":["full table scan"]}]}`,
		},
		{
			name: "mysql 9 table scan", engine: "mysql",
			input: `{"query_plan":{"operation":"Filter: (orders.total_cents > 0)","access_type":"filter","inputs":[{"operation":"Table scan on orders","table_name":"orders","access_type":"table","estimated_rows":4.0,"condition":"(orders.total_cents > 0)"}]}}`,
			root:  `{"op":"query_block","children":[{"op":"table","object":"orders","est_rows":4,"detail":"(orders.total_cents > 0)","warnings":["full table scan"]}]}`,
		},
		{
			name: "mysql indexed reference", engine: "mysql",
			input: `{"query_block":{"table":{"table_name":"customers","access_type":"eq_ref","key":"PRIMARY","rows_examined_per_scan":1}}}`,
			root:  `{"op":"query_block","children":[{"op":"eq_ref","object":"customers","est_rows":1,"detail":"key: PRIMARY"}]}`,
		},
		{
			name: "postgres sequential scan", engine: "postgres",
			input: `[{"Plan":{"Node Type":"Aggregate","Plan Rows":1,"Plans":[{"Node Type":"Seq Scan","Relation Name":"orders","Plan Rows":5000,"Filter":"(status = 'paid')"}]}}]`,
			root:  `{"op":"Aggregate","est_rows":1,"children":[{"op":"Seq Scan","object":"orders","est_rows":5000,"detail":"(status = 'paid')","warnings":["sequential scan (full table)"]}]}`,
		},
		{
			name: "postgres index scan", engine: "postgres",
			input: `[{"Plan":{"Node Type":"Index Scan","Relation Name":"customers","Index Name":"customers_pkey","Plan Rows":1,"Index Cond":"(id = 1)"}}]`,
			root:  `{"op":"Index Scan","object":"customers","est_rows":1,"detail":"(id = 1)"}`,
		},
		{
			name: "clickhouse merge tree read", engine: "clickhouse",
			input: `[{"Plan":{"Node Type":"Expression","Plans":[{"Node Type":"ReadFromMergeTree","Description":"analytics.events"}]}}]`,
			root:  `{"op":"Expression","children":[{"op":"ReadFromMergeTree","object":"analytics.events"}]}`,
		},
		{
			name: "mongo collection scan", engine: "mongodb",
			input: `{"queryPlanner":{"winningPlan":{"stage":"COLLSCAN","filter":{"status":"paid"}}}}`,
			root:  `{"op":"COLLSCAN","detail":"{\"status\":\"paid\"}","warnings":["collection scan (COLLSCAN)"]}`,
		},
		{
			name: "mongo indexed child", engine: "mongodb",
			input: `{"queryPlanner":{"winningPlan":{"stage":"FETCH","inputStage":{"stage":"IXSCAN","indexName":"status_1","keyPattern":{"status":1}}}}}`,
			root:  `{"op":"FETCH","children":[{"op":"IXSCAN","object":"status_1"}]}`,
		},
		{
			name: "mongo 7 slot based plan", engine: "mongodb",
			input: `{"queryPlanner":{"winningPlan":{"queryPlan":{"stage":"COLLSCAN"}}}}`,
			root:  `{"op":"COLLSCAN","warnings":["collection scan (COLLSCAN)"]}`,
		},
		{
			name: "mysql object field traversal order", engine: "mysql",
			input: `{"query_block":{"z":{"table_name":"outer","a":{"table_name":"inner"}},"a":{"table_name":"last","using_temporary_table":true}}}`,
			root:  `{"op":"query_block","warnings":["Using temporary"],"children":[{"op":"table","object":"outer"},{"op":"table","object":"inner"},{"op":"table","object":"last"}]}`,
		},
		{
			name: "postgres null and empty field precedence", engine: "postgres",
			input: `{"Plan":{"Node Type":"","Relation Name":null,"Index Name":"unused","Plan Rows":0,"Index Cond":false,"Filter":"unused"}}`,
			root:  `{"op":"","est_rows":0}`,
		},
		{
			name: "mongo ordered compact detail and both child shapes", engine: "mongodb",
			input: `{"stage":"OR","filter":{ "z" : "<a>", "a" : 3.25 },"inputStage":{"stage":"FETCH","keyPattern":{"z":1,"a":-1}},"inputStages":[null,{"stage":"COLLſCAN","indexName":""}]}`,
			root:  `{"op":"OR","detail":"{\"z\":\"<a>\",\"a\":3.25}","children":[{"op":"FETCH","detail":"{\"z\":1,\"a\":-1}"},{"op":"stage"},{"op":"COLLſCAN","object":""}]}`,
		},
		{
			name: "postgres long detail limited by unicode scalar count", engine: "postgres",
			input: `{"Filter":"` + strings.Repeat("é", 161) + `"}`,
			root:  `{"op":"Plan","detail":"` + strings.Repeat("é", 159) + `…"}`,
		},
		{
			name: "mongo detail preserves wide native numbers", engine: "mongodb",
			input: `{"stage":"FETCH","filter":{"large":9007199254740993}}`,
			root:  `{"op":"FETCH","detail":"{\"large\":9007199254740993}"}`,
		},
		{
			name: "native null plan preserved", engine: "clickhouse",
			input: `null`,
			root:  `{"op":"Plan"}`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			input := `{"engine":"` + test.engine + `","plan":` + test.input + `}`
			want := `{"engine":"` + test.engine + `","root":` + test.root + `,"raw":` + test.input + `}`
			checkPlan(t, input, want)
		})
	}
}

func TestClickHouseText(t *testing.T) {
	root := `"root":{"op":"EXPLAIN","children":[{"op":"Expression (Projection)"},{"op":"ReadFromMergeTree (analytics.events)"}]}`
	lines := `["Expression (Projection)","  ReadFromMergeTree (analytics.events)","  "]`
	want := `{"engine":"clickhouse",` + root + `,"raw":` + lines + `}`
	checkPlan(t, `{"engine":"clickhouse","format":"text","plan":`+lines+`}`, want)
	checkPlan(t, `{"engine":"clickhouse","format":"text","plan":"Expression (Projection)\n  ReadFromMergeTree (analytics.events)\n  "}`, want)
	checkPlan(t, `{"engine":"clickhouse","format":"text","plan":[]}`, `{"engine":"clickhouse","root":{"op":"EXPLAIN"},"raw":[]}`)
}

func TestInvalidPlanRequests(t *testing.T) {
	for _, input := range []string{
		`{"engine":"postgres","plan":`,
		`{"engine":"redis","plan":{}}`,
		`{"engine":"postgres","format":"text","plan":"some text"}`,
		`{"engine":"clickhouse","format":"xml","plan":{}}`,
		`{"engine":"postgres"}`,
		`{"engine":"clickhouse","format":"text","plan":null}`,
		`{"engine":"clickhouse","format":"text","plan":["ok",null]}`,
	} {
		if _, err := Handle(json.RawMessage(input)); err == nil {
			t.Errorf("Handle(%s) succeeded", input)
		}
	}
}

func checkPlan(t *testing.T, input, want string) {
	t.Helper()
	response, err := Handle(json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var gotDTO, wantDTO any
	gotDecoder := json.NewDecoder(bytes.NewReader(got))
	gotDecoder.UseNumber()
	if err := gotDecoder.Decode(&gotDTO); err != nil {
		t.Fatal(err)
	}
	wantDecoder := json.NewDecoder(strings.NewReader(want))
	wantDecoder.UseNumber()
	if err := wantDecoder.Decode(&wantDTO); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotDTO, wantDTO) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func BenchmarkHandle(b *testing.B) {
	accesses := strings.Repeat(`{"table":{"table_name":"orders","access_type":"ALL","rows_examined_per_scan":1000}},`, 63) +
		`{"table":{"table_name":"customers","access_type":"eq_ref","key":"PRIMARY"}}`
	input := json.RawMessage(`{"engine":"mysql","plan":{"query_block":{"using_filesort":true,"nested_loop":[` + accesses + `]}}}`)
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Handle(input); err != nil {
			b.Fatal(err)
		}
	}
}
