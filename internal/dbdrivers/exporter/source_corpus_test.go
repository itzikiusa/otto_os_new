package exporter

import (
	"bytes"
	"context"
	"otto/internal/dbdrivers/model"
	"testing"
)

// These fixtures retain the source export.rs format assertions; separate
// backpressure/path tests cover the source async handoff and Go IO adaptation.
func TestSourceExportFormatCorpus(t *testing.T) {
	for _, c := range []struct {
		name string
		f    model.ExportFormat
		cols []string
		rows [][]any
		want string
	}{
		{"csv_no_header_quotes_specials", model.CSV, []string{"a", "b", "c"}, [][]any{{"plain", "has,comma", "has\"quote and\nnewline"}}, "plain,\"has,comma\",\"has\"\"quote and\nnewline\"\n"},
		{"csv_with_names_emits_header", model.CSVWithNames, []string{"id", "name"}, [][]any{{1, "Ada"}, {2, nil}}, "id,name\n1,Ada\n2,\n"},
		{"csv_header_name_with_comma_is_quoted", model.CSVWithNames, []string{"a,b", "c"}, nil, "\"a,b\",c\n"},
		{"tsv_no_header_replaces_control_chars", model.TSV, []string{"a", "b"}, [][]any{{"with\ttab", "with\nnewline"}}, "with tab\twith newline\n"},
		{"tsv_with_names_emits_header", model.TSVWithNames, []string{"x", "y"}, [][]any{{true, 3.5}}, "x\ty\ntrue\t3.5\n"},
		{"json_is_a_single_array_of_objects", model.JSON, []string{"id", "tags"}, [][]any{{1, []string{"a", "b"}}, {2, nil}}, `[{"id":1,"tags":["a","b"]},{"id":2,"tags":null}]`},
		{"json_empty_result_is_empty_array", model.JSON, []string{"a"}, nil, "[]"},
		{"ndjson_is_one_object_per_line", model.NDJSON, []string{"a", "b"}, [][]any{{"x", 1}, {"y", 2}}, "{\"a\":\"x\",\"b\":1}\n{\"a\":\"y\",\"b\":2}\n"},
		{"ndjson_embedded_string", model.NDJSON, []string{"c"}, [][]any{{"a,\"b\"\n"}}, "{\"c\":\"a,\\\"b\\\"\\n\"}\n"},
		{"csv_guards_leading_formula_strings", model.CSV, []string{"a", "b", "c"}, [][]any{{"=cmd|' /C calc'!A0", -5, "@SUM(1)"}}, "'=cmd|' /C calc'!A0,-5,'@SUM(1)\n"},
		{"ndjson_preserves_formula_strings", model.NDJSON, []string{"a"}, [][]any{{"=1+1"}}, "{\"a\":\"=1+1\"}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			columns := make([]model.Column, len(c.cols))
			for i, n := range c.cols {
				columns[i].Name = n
			}
			s := NewSink(NewDirectWriter(&out), c.f)
			if e := s.Header(columns); e != nil {
				t.Fatal(e)
			}
			for _, r := range c.rows {
				if e := s.Row(r); e != nil {
					t.Fatal(e)
				}
			}
			counts, e := s.Finish(context.Background())
			if e != nil || out.String() != c.want || counts.Rows != uint64(len(c.rows)) || counts.Bytes != uint64(len(c.want)) {
				t.Fatal(out.String(), counts, e)
			}
		})
	}
}
func TestSourceWriteRawCountsBytesNotRows(t *testing.T) {
	var out bytes.Buffer
	s := NewSink(NewDirectWriter(&out), model.CSV)
	if e := s.Raw([]byte("a,b\n1,2\n")); e != nil {
		t.Fatal(e)
	}
	s.AddRows(1)
	c, e := s.Finish(context.Background())
	if e != nil || out.String() != "a,b\n1,2\n" || c.Rows != 1 || c.Bytes != 8 {
		t.Fatal(out.String(), c, e)
	}
}
