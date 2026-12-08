package recap

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestArchiveMetadataTypedDecodePreservesSourceStructRules(t *testing.T) {
	m := archiveMetadata("alice")
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{`,"unused":"\ud800"}`, `,"unused":[[[true]]]}`} {
		body := append(append([]byte{}, raw[:len(raw)-1]...), []byte(suffix)...)
		var got Metadata
		if err := json.Unmarshal(body, &got); err != nil || got.ID != m.ID {
			t.Fatal("ordinary unknown fields must remain IgnoredAny", err)
		}
	}
	for _, body := range [][]byte{bytes.Replace(raw, []byte(`"capture_epoch":2`), []byte(`"capture_epoch":2.0`), 1), bytes.Replace(raw, []byte(`"owner_id":"alice"`), []byte(`"owner_id":false`), 1), bytes.Replace(raw, []byte(`"status":"capturing"`), []byte(`"status":"unknown"`), 1), append(append([]byte{}, raw[:len(raw)-1]...), []byte(`,"owner_id":"duplicate"}`)...)} {
		var got Metadata
		if err := json.Unmarshal(body, &got); err == nil {
			t.Fatal("source typed metadata failure accepted")
		}
	}
	// Public snapshots own their optional string pointers.
	s, a, _ := archiveFixture(t)
	copy := a.Metadata()
	*copy.SpeechError = "changed"
	if *a.Metadata().SpeechError == "changed" || *s.List("alice")[0].SpeechError == "changed" {
		t.Fatal("metadata alias escaped")
	}
}

func TestArchivePayloadSupportsEverySourceEventVariant(t *testing.T) {
	cases := []string{
		`{"type":"capture","state":"paused","reason":null,"started_at":null}`,
		`{"type":"participants","members":[]}`,
		`{"type":"chat","message":{"seq":1,"member_id":"m","name":"Member","text":"Text","nonce":"n","created_at":"now"}}`,
		`{"type":"terminal","data_base64":"AA=="}`,
		`{"type":"presentation","operation":"stop","presentation":{"id":"p","member_id":"m","generation":1,"title":"Title","width":1,"height":2,"clear_epoch":0}}`,
		`{"type":"annotation","annotation":{"id":"a","source_id":"p","source_generation":1,"clear_epoch":0,"grant_epoch":0,"member_id":"m","tool":"pen","points":[{"x":1.0,"y":0.0}],"expires_at":"now"}}`,
		`{"type":"annotations_cleared","source_id":"p","clear_epoch":1}`,
		`{"type":"annotation_removed","source_id":"p","annotation_id":"a"}`,
		`{"type":"audio_pending","member_id":"m","member_name":"Member","sequence":1,"offset_ms":0,"duration_ms":10}`,
		`{"type":"speech","member_id":"m","member_name":"Member","sequence":1,"offset_ms":0,"segments":[{"start_ms":0,"end_ms":10,"text":"Speech"}]}`,
		`{"type":"screen","source_id":"p","source_generation":1,"title":"Title","image_id":"i","offset_ms":0,"text":"Image"}`,
		`{"type":"gap","kind":"speech","member_id":null,"source_id":null,"reason":"Unavailable"}`,
	}
	for _, body := range cases {
		var payload EventData
		if err := json.Unmarshal([]byte(body), &payload); err != nil {
			t.Fatal(err)
		}
		raw, err := payload.MarshalJSON()
		if err != nil || string(raw) != body {
			t.Fatalf("source variant projection mismatch: %s %v", raw, err)
		}
	}
	for _, body := range []string{`{"type":"unknown"}`, `{"type":"terminal"}`, `{"type":"terminal","data_base64":"x","data_base64":"y"}`, `{"type":"gap","kind":"x","reason":false}`, `{"type":"terminal","data_base64":"x","unused":"\ud800"}`} {
		var payload EventData
		if json.Unmarshal([]byte(body), &payload) == nil {
			t.Fatal("invalid tagged payload accepted")
		}
	}
}

func TestArchiveTypedPointIntegerSerializesAsSourceF64(t *testing.T) {
	raw := `{"type":"annotation","annotation":{"id":"a","source_id":"p","source_generation":1,"clear_epoch":0,"grant_epoch":0,"member_id":"m","tool":"pen","points":[{"x":1,"y":0}],"expires_at":"now"}}`
	var p EventData
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p.raw), `"x":1.0,"y":0.0`) {
		t.Fatal("typed f64 serialization lost source number kind")
	}
}
