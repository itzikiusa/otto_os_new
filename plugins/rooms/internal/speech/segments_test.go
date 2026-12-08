package speech

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestSegmentsTrimClampAndKeepRecognizerOrder(t *testing.T) {
	segments, err := Segments([]byte(`{"transcription":[
		{"text":" \tשלום ","offsets":{"from":500,"to":950}},
		{"text":"   ","offsets":{"from":0,"to":10}},
		{"text":"\uD83D\uDE00 first ","offsets":{"from":0,"to":1001}},
		{"text":"\u00A0English\u2028","offsets":{"from":50,"to":50}}
	]}`), 1000)
	want := []Segment{
		{StartMS: 500, EndMS: 950, Text: "שלום"},
		{StartMS: 0, EndMS: 1000, Text: "😀 first"},
		{StartMS: 50, EndMS: 50, Text: "English"},
	}
	if err != nil || !reflect.DeepEqual(segments, want) {
		t.Fatalf("got %#v, %v, want %#v", segments, err, want)
	}
}

func TestSegmentsKeepNativeErrors(t *testing.T) {
	tests := []struct {
		document string
		err      error
	}{
		{`{"transcription":[`, errJSON},
		{`{"transcription":[{"text":"\uD800","offsets":{"from":0,"to":1}}]}`, errJSON},
		{`{"transcription":[],"unknown":1e900}`, errJSON},
		{`{"transcription":null}`, errMissing},
		{`{"transcription":[{"offsets":{"from":0,"to":1}}]}`, errText},
		{`{"transcription":[{"text":" "}]}`, errOffsets},
		{`{"transcription":[{"text":"ok","offsets":{"from":1.0,"to":1}}]}`, errOffsets},
		{`{"transcription":[{"text":"ok","offsets":{"from":1,"to":0}}]}`, errRange},
		{`{"transcription":[{"text":"ok","offsets":{"from":0,"to":2001}}]}`, errRange},
		{`{"transcription":[{"text":"` + strings.Repeat("ש", 8193) + `","offsets":{"from":0,"to":1}}]}`, errRange},
	}
	for _, trial := range tests {
		if _, err := Segments([]byte(trial.document), 1000); err != trial.err {
			t.Errorf("got %v, want %v", err, trial.err)
		}
	}
	large := strings.Repeat(" ", maxTranscriptBytes+1)
	if _, err := Segments([]byte(large), 1000); err != errTranscript {
		t.Fatalf("oversized transcript produced %v", err)
	}
	if _, err := Segments([]byte{'{', 0xff}, 1000); err != errJSON {
		t.Fatalf("invalid UTF-8 produced %v", err)
	}
}

func TestParallelSegmentsKeepOnlyTheEarliestFailure(t *testing.T) {
	entries := make([]json.RawMessage, 320)
	for index := range entries {
		entries[index] = json.RawMessage(fmt.Sprintf(`{"text":"segment %d","offsets":{"from":0,"to":9}}`, index))
	}
	encode := func() []byte {
		data, err := json.Marshal(map[string]any{"transcription": entries})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	segments, err := Segments(encode(), 10)
	if err != nil || len(segments) != len(entries) {
		t.Fatal(len(segments), err)
	}
	for index, segment := range segments {
		if segment.Text != fmt.Sprintf("segment %d", index) {
			t.Fatalf("segment order changed at %d", index)
		}
	}
	entries[79] = json.RawMessage(`{"text":"first error","offsets":{"from":15,"to":16}}`)
	entries[160] = json.RawMessage(`{"text":"later error"}`)
	if _, err := Segments(encode(), 10); err != errRange {
		t.Fatalf("got %v, want first failure %v", err, errRange)
	}
}

func TestDurationHeadroomSaturates(t *testing.T) {
	result, err := Segments([]byte(`{"transcription":[{"text":"end","offsets":{"from":18446744073709551614,"to":18446744073709551615}}]}`), math.MaxUint64)
	if err != nil || len(result) != 1 || result[0].EndMS != math.MaxUint64 {
		t.Fatal(result, err)
	}
}
