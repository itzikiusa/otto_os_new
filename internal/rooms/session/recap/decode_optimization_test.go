package recap

import (
	"encoding/json"
	"errors"
	"otto/internal/serdejson"
	"reflect"
	"strings"
	"testing"
)

func originalEventDecode(e *Event, raw []byte) error {
	s := serdejson.Schema{Name: "RecapEvent", Fields: []serdejson.Field{field("seq", serdejson.Uint64), field("created_at", serdejson.String), field("capture_epoch", serdejson.Uint64), {Name: "payload", Required: true, Decode: func(raw []byte) (int, *serdejson.Error) {
		v, n, err := serdejson.DecodeFieldPrefixAtDepth(raw, serdejson.Field{Kind: serdejson.Value}, 1)
		if err != nil {
			return n, err
		}
		if _, err := decodePayload(v); err != nil {
			return n, &serdejson.Error{Category: serdejson.Data, Message: err.Error()}
		}
		return n, nil
	}}}}
	fields, failure := serdejson.Parse(raw, s)
	if failure != nil {
		return errors.New(failure.Plain())
	}
	seq, _ := canonicalField(fields["seq"], s.Fields[0])
	var out Event
	_ = json.Unmarshal(seq, &out.Seq)
	_ = json.Unmarshal(fields["created_at"], &out.CreatedAt)
	_ = json.Unmarshal(fields["capture_epoch"], &out.CaptureEpoch)
	p, err := decodePayload(fields["payload"])
	if err != nil {
		return err
	}
	out.Payload = p
	*e = out
	return nil
}
func TestEventDecodeOptimizationPreservesBaselineErrorsAndCommit(t *testing.T) {
	corpus := []string{
		`{"seq":1,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","data_base64":"eHg="}}`,
		`[18446744073709551615,"now",2,["terminal","eHg="]]`,
		`{"payload":{"type":"screen","source_id":"x","source_generation":1,"title":"<source>&\u2028","image_id":"i","offset_ms":2,"text":"text"},"seq":3,"capture_epoch":4,"created_at":"now"}`,
		`{"payload":{"type":"terminal","data_base64":null},"seq":"bad","capture_epoch":2,"created_at":"now"}`,
		`{"seq":"bad","payload":{"type":"terminal","data_base64":null},"capture_epoch":2,"created_at":"now"}`,
		`{"seq":1,"created_at":"now","capture_epoch":2,"payload":{"type":"missing","data_base64":"x"}}`,
		`{"seq":1,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","data_base64":"first"},"payload":{"type":"terminal","data_base64":"second"}}`,
		`{"seq":1,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","type":"gap","data_base64":"x"}}`,
		`{"seq":1,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","data_base64":"x\ud800"}}`,
		`{"seq":-1,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","data_base64":"x"}}`,
		`{"seq":1.0,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","data_base64":"x"}}`,
		`{"seq":1,"created_at":"now","capture_epoch":2}`, `null`, `[]`, `{`,
	}
	large := strings.Repeat("e", 20480)
	corpus = append(corpus, `{"seq":1,"created_at":"now","capture_epoch":2,"payload":{"type":"terminal","data_base64":"`+large+`"}}`)
	for i, raw := range corpus {
		before := Event{Seq: 77, CreatedAt: "unchanged", CaptureEpoch: 9, Payload: Terminal("old")}
		got, want := before, before
		ge := got.UnmarshalJSON([]byte(raw))
		we := originalEventDecode(&want, []byte(raw))
		msg := func(e error) string {
			if e == nil {
				return ""
			}
			return e.Error()
		}
		if msg(ge) != msg(we) || !reflect.DeepEqual(got, want) {
			t.Fatalf("case%d error got=%q want=%q event=%#v/%#v", i, msg(ge), msg(we), got, want)
		}
		if ge != nil && !reflect.DeepEqual(got, before) {
			t.Fatalf("case%d failed parse committed receiver", i)
		}
	}
}
