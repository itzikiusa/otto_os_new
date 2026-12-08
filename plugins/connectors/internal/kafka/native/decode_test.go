package native

import (
	"bytes"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/orderedjson"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSourceDecodeJSONObject(t *testing.T) {
	d := DecodePayload([]byte(`{"a":1,"b":[2,3]}`), Auto)
	if d.Format != "json" || !strings.Contains(d.Text, `"a"`) {
		t.Fatal(d)
	}
}
func TestSourceDecodePlainText(t *testing.T) {
	d := DecodePayload([]byte("hello world"), Auto)
	if d.Format != "string" || d.Text != "hello world" {
		t.Fatal(d)
	}
}
func TestSourceDecodeBinaryFallsBackHex(t *testing.T) {
	d := DecodePayload([]byte{255, 254, 0, 1, 153}, Auto)
	if d.Format != "hex" || d.RawBase64 == nil {
		t.Fatal(d)
	}
}
func TestSourceDecodeNullTombstone(t *testing.T) {
	if d := DecodePayload(nil, Auto); d.Format != "null" {
		t.Fatal(d)
	}
}
func TestSourceProtobufWireRoundtrip(t *testing.T) {
	v, ok := ProtobufWireToJSON([]byte{8, 150, 1, 18, 2, 'h', 'i'})
	if !ok {
		t.Fatal("decode")
	}
	a, _ := v.Get("1")
	b, _ := v.Get("2")
	if a != uint64(150) || b != "hi" {
		t.Fatal(a, b)
	}
}
func TestSourceProtobufNestedAndRepeated(t *testing.T) {
	v, ok := ProtobufWireToJSON([]byte{8, 1, 8, 2, 26, 3, 10, 1, 'x'})
	if !ok {
		t.Fatal("decode")
	}
	a, _ := v.Get("1")
	b, _ := v.Get("3")
	raw, e := orderedjson.Marshal(a)
	if e != nil || string(raw) != "[1,2]" {
		t.Fatal(a, e)
	}
	nested, ok := b.(*orderedjson.Object)
	if !ok {
		t.Fatal(b)
	}
	s, _ := nested.Get("1")
	if s != "x" {
		t.Fatal(s)
	}
}
func TestSourceConfluentFrameParse(t *testing.T) {
	id, body, ok := ConfluentFrame(append([]byte{0, 0, 0, 0, 7}, []byte("body")...))
	if !ok || id != 7 || !bytes.Equal(body, []byte("body")) {
		t.Fatal(id, body, ok)
	}
	if _, _, ok = ConfluentFrame([]byte("xx")); ok {
		t.Fatal("shortframe")
	}
}
func TestSourcePreviewCapsBigPayloadsOnly(t *testing.T) {
	small := DecodePayload([]byte(`{"a":1}`), Auto)
	p := small
	ToPreview(&p)
	if p.Truncated || p.Text != small.Text || p.RawBase64 == nil {
		t.Fatal(p)
	}
	p = DecodePayload([]byte(`{"k":"`+strings.Repeat("é", 4000)+`"}`), Auto)
	ToPreview(&p)
	if !p.Truncated || len(p.Text) > PreviewBytes || p.RawBase64 != nil || !utf8.ValidString(p.Text) {
		t.Fatal(p)
	}
}
func TestDecodeSourceBoundaries(t *testing.T) {
	for _, v := range []struct {
		b      []byte
		format ValueFormat
		want   string
	}{{[]byte{}, Auto, "hex"}, {[]byte("42"), Auto, "string"}, {[]byte("42"), JSON, "json"}, {[]byte("true"), Avro, "string"}, {[]byte{0}, UTF8, "hex"}, {[]byte("x\u0085y"), UTF8, "hex"}, {[]byte("x\ty\nz\r"), UTF8, "string"}, {[]byte{8, 1}, Protobuf, "protobuf"}, {[]byte{0, 1}, Protobuf, "hex"}} {
		d := DecodePayload(v.b, v.format)
		if d.Format != v.want {
			t.Fatal(v, d)
		}
	}
	for _, n := range []int{256 * 1024, 256*1024 + 1} {
		d := DecodePayload(bytes.Repeat([]byte{'x'}, n), UTF8)
		if (d.RawBase64 != nil) != (n == 256*1024) {
			t.Fatal(n)
		}
	}
	d := DecodePayload([]byte(`{"z":1,"a":"<x>","z":2}`), JSON)
	if strings.Index(d.Text, `"z"`) > strings.Index(d.Text, `"a"`) || !strings.Contains(d.Text, "<x>") {
		t.Fatal(d.Text)
	}
	for _, b := range [][]byte{{}, {0}, {8}, {11}, {18, 255}, {8, 128, 128, 128, 128, 128, 128, 128, 128, 128, 128}} {
		if _, ok := ProtobufWireToJSON(b); ok {
			t.Fatal(b)
		}
	}
	id, _, ok := ConfluentFrame([]byte{0, 255, 255, 255, 255})
	if !ok || id != -1 {
		t.Fatal(id, ok)
	}
	v := orderedjson.New()
	v.Set("id", json.Number("9007199254740993"))
	a, e := AvroPayload(v, 3, []byte{1})
	if e != nil || a.SchemaID == nil || *a.SchemaID != 3 || !strings.Contains(a.Text, "9007199254740993") {
		t.Fatal(a)
	}
}

func TestCurrentLargePreviewKeepsOnlyTheRawTextPrefix(t *testing.T) {
	wire := []byte(`{"payload":"` + strings.Repeat("é", 256*1024) + `"}`)
	preview := DecodePayloadPreview(wire, Auto)
	if !preview.Truncated || preview.RawBase64 != nil || preview.Format != "json" || !utf8.ValidString(preview.Text) || len(preview.Text) > PreviewBytes {
		t.Fatalf("invalid preview: %+v", preview)
	}
	if !bytes.HasPrefix(wire, []byte(preview.Text)) || !strings.HasPrefix(preview.Text, `{"payload":"`) {
		t.Fatal("large preview did not preserve the unformatted text prefix")
	}
	for _, format := range []ValueFormat{Hex, Base64, UTF8} {
		p := DecodePayloadPreview(wire, format)
		if p.RawBase64 != nil || !p.Truncated || len(p.Text) > PreviewBytes {
			t.Fatal(format, p)
		}
	}
}

func TestCurrentConfluentNonAvroPayloadCarriesNoticeAndOriginalFrame(t *testing.T) {
	frame := append([]byte{0, 0, 0, 0, 7}, []byte(`{"body":1}`)...)
	id, body, _ := ConfluentFrame(frame)
	decoded := UndecodedSchemaPayload("json", id, body, frame)
	if decoded.SchemaID == nil || *decoded.SchemaID != 7 || decoded.Format != "json" || decoded.Notice == nil || *decoded.Notice != "Schema 7 is JSON Schema; only Avro is decoded, so this is the raw payload." {
		t.Fatal(decoded)
	}
	if decoded.RawBase64 == nil || *decoded.RawBase64 != *rawFor(frame) {
		t.Fatal(decoded)
	}
}

func BenchmarkKafkaLargeJSONPreview(b *testing.B) {
	wire := []byte(`{"payload":"` + strings.Repeat("x", 1024*1024) + `"}`)
	b.Run("direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = DecodePayloadPreview(wire, Auto)
		}
	})
	b.Run("decode-then-trim", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			p := DecodePayload(wire, Auto)
			ToPreview(&p)
		}
	})
}
