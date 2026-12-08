package clickhouse

import (
	"encoding/json"
	"fmt"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"reflect"
	"strings"
	"testing"
)

func compactReply(rows []string, extra string) string {
	return "{\n\t\"meta\": [{\"name\":\"n\",\"type\":\"UInt64\"},{\"name\":\"s\",\"type\":\"String\"}],\n\t\"data\":\n\t[\n" + strings.Join(rows, ",\n") + "\n\t],\n" + extra + "\t\"rows\":2,\n\t\"statistics\":{\"bytes_read\":16}\n}\n"
}
func capPointer(n uint64) *uint64 { return &n }
func feedCompact(t *testing.T, s *compactStream, body string) {
	t.Helper()
	if e := s.PushLines([]byte(body)); e != nil {
		t.Fatal(e)
	}
}
func TestSourceCompactRowsMetadataStatisticsAndCap(t *testing.T) {
	body := compactReply([]string{`[1,"a"]`, `[2,"b,]"]`}, "")
	s := newCompactStream(capPointer(10))
	feedCompact(t, s, body)
	raw, e := s.Finish()
	if e != nil || !reflect.DeepEqual(raw.Meta, []model.Column{model.TypedColumn("n", "UInt64"), model.TypedColumn("s", "String")}) || !reflect.DeepEqual(raw.Data, [][]any{{json.Number("1"), "a"}, {json.Number("2"), "b,]"}}) || raw.BytesRead != 16 || !raw.Prepared || raw.Partial || raw.TruncatedBytes {
		t.Fatal(raw, e)
	}
	s = newCompactStream(capPointer(1))
	feedCompact(t, s, body)
	raw, e = s.Finish()
	if e != nil || !s.stopped || len(raw.Data) != 1 || raw.Partial || !raw.Prepared || raw.BytesRead != 16 {
		t.Fatal(raw, e)
	}
	cut := body[:strings.LastIndex(body, "\n\t],")]
	s = newCompactStream(capPointer(1))
	feedCompact(t, s, cut)
	raw, e = s.Finish()
	if e != nil || len(raw.Data) != 1 || !raw.Partial {
		t.Fatal(raw, e)
	}
}
func TestSourceCompactByteBudgetKeepsOneRowAndCellProvenance(t *testing.T) {
	s := newCompactStream(capPointer(10))
	s.budget = model.NewByteBudget(5)
	feedCompact(t, s, compactReply([]string{`[1,"aaaaaaaaaa"]`, `[2,"bbbbbbbbbb"]`}, ""))
	raw, e := s.Finish()
	if e != nil || len(raw.Data) != 1 || !raw.TruncatedBytes || raw.Partial {
		t.Fatal(raw, e)
	}
	giant := strings.Repeat("x", model.MaxCellChars+1)
	body := compactReply([]string{fmt.Sprintf("[1,%q]", giant)}, "")
	s = newCompactStream(capPointer(10))
	feedCompact(t, s, body)
	raw, e = s.Finish()
	if e != nil || !raw.CellsTruncated || !strings.Contains(raw.Data[0][1].(string), "truncated 1 chars") {
		t.Fatal(raw.CellsTruncated, e)
	}
}
func TestSourceCompactExceptionsNeverBecomePartialSuccess(t *testing.T) {
	body := compactReply([]string{`[1,"a"]`}, "\t\"exception\":\"Code: 241. DB::Exception: Memory limit exceeded. (MEMORY_LIMIT_EXCEEDED)\",\n")
	s := newCompactStream(capPointer(10))
	feedCompact(t, s, body)
	if _, e := s.Finish(); e == nil || !strings.Contains(e.Error(), "MEMORY_LIMIT_EXCEEDED") || !strings.HasSuffix(e.Error(), "STREAMED_ROWS: 1") {
		t.Fatal(e)
	}
	body = compactReply([]string{`[1,"a"]`}, "")
	body = body[:strings.LastIndex(body, "\n\t],")] + ",\nCode: 241. DB::Exception: Memory limit exceeded. (MEMORY_LIMIT_EXCEEDED) (version 24.8)\n"
	s = newCompactStream(capPointer(10))
	if e := s.PushLines([]byte(body)); e == nil || !strings.Contains(e.Error(), "MEMORY_LIMIT_EXCEEDED") {
		t.Fatal(e)
	}
}
func TestSourceWholeFallbackAndLosslessDuplicateMaps(t *testing.T) {
	body := `{"meta":[{"name":"x","type":"UInt8"}],"data":[[1],[2]],"rows":2,"statistics":{"bytes_read":7}}`
	s := newCompactStream(capPointer(10))
	feedCompact(t, s, body)
	raw, e := s.Finish()
	if e != nil || len(raw.Data) != 2 || raw.BytesRead != 7 || raw.Prepared {
		t.Fatal(raw, e)
	}
	body = `{"meta":[{"name":"m","type":"Map(String, UInt8)"}],"data":[[{"same":1,"same":2}]],"statistics":{}}`
	raw, e = decodeJSONReply(body)
	want := [][]any{{[]any{[]any{"same", json.Number("1")}, []any{"same", json.Number("2")}}}}
	if e != nil || !reflect.DeepEqual(raw.Data, want) {
		t.Fatal(raw, e)
	}
	s = newCompactStream(capPointer(10))
	feedCompact(t, s, body)
	streamed, e := s.Finish()
	if e != nil || !reflect.DeepEqual(streamed.Data, want) {
		t.Fatal(streamed, e)
	}
}

func TestSourceDuplicateMapKeysExactNestedAssertions(t *testing.T) {
	body := compactReply([]string{`[{"key":1,"key":2}, {"nested":{"x":3,"x":4}}]`}, "")
	expected := []any{[]any{"key", json.Number("1")}, []any{"key", json.Number("2")}}
	parsed, e := decodeJSONReply(body)
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(parsed.Data[0][0], expected) {
		t.Fatal(parsed.Data)
	}
	stream := newCompactStream(capPointer(10))
	feedCompact(t, stream, body)
	raw, e := stream.Finish()
	if e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(raw.Data[0][0], expected) {
		t.Fatal(raw.Data)
	}
	nested := map[string]any{"nested": []any{[]any{"x", json.Number("3")}, []any{"x", json.Number("4")}}}
	if !reflect.DeepEqual(raw.Data[0][1], nested) {
		t.Fatal(raw.Data[0][1])
	}
}
func TestSourceStreamedNestedCellsKeepTruncationProvenance(t *testing.T) {
	state := newCompactStream(capPointer(1))
	state.phase = phaseData
	state.accept([]any{map[string]any{"nested": strings.Repeat("x", model.MaxCellChars+1)}})
	raw, e := state.Finish()
	if e != nil || !raw.CellsTruncated {
		t.Fatal(raw.CellsTruncated, e)
	}
}
func TestSourceMidstreamExceptionFullErrorAndBrokenJSON(t *testing.T) {
	body := `{"meta":[{"name":"x","type":"UInt8"}],"data":[[1],[2],[3]],"rows":3,"exception":"Code: 241. DB::Exception: Memory limit (for query) exceeded. (MEMORY_LIMIT_EXCEEDED) (version 24.8.4.13 (official build))"}`
	_, e := decodeJSONReply(body)
	if e == nil || e.Error() != "Code: 241. DB::Exception: Memory limit (for query) exceeded. (MEMORY_LIMIT_EXCEEDED)\nSTREAMED_ROWS: 3" {
		t.Fatal(e)
	}
	body = "{\"meta\":[{\"name\":\"x\",\"type\":\"UInt8\"}],\"data\":[[1],[2]\nCode: 159. DB::Exception: Timeout exceeded: elapsed 30.0001 seconds, maximum: 30. (TIMEOUT_EXCEEDED) (version 24.8.4.13 (official build))\n"
	_, e = decodeJSONReply(body)
	if e == nil || !strings.HasPrefix(e.Error(), "Code: 159. DB::Exception: Timeout exceeded") {
		t.Fatal(e)
	}
	if !strings.HasSuffix(e.Error(), "(TIMEOUT_EXCEEDED)\nSTREAMED_ROWS: unknown") {
		t.Fatal(e)
	}
	if strings.Contains(e.Error(), "trailing characters") {
		t.Fatal(e)
	}
	if _, e = decodeJSONReply("{\"data\":[[1]"); e == nil {
		t.Fatal("source broken body accepted")
	}
	ok, e := decodeJSONReply(`{"meta":[],"data":[[1]]}`)
	if e != nil || len(ok.Data) != 1 {
		t.Fatal(ok, e)
	}
}
