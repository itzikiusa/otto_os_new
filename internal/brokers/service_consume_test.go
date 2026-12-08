package brokers

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestSourceServiceConsumeWaitAndLimitAreClamped(t *testing.T) {
	var req ConsumeReq
	if err := json.Unmarshal([]byte(`{"limit":0,"max_wait_ms":86400000}`), &req); err != nil {
		t.Fatal(err)
	}
	b := boundedConsumeReq(req)
	if b.MaxWaitMS == nil || *b.MaxWaitMS != 30000 {
		t.Fatal(b)
	}
	if b.Limit != 1 {
		t.Fatal(b.Limit)
	}
	if *req.MaxWaitMS != 86400000 {
		t.Fatal("caller request mutated")
	}
	if err := json.Unmarshal([]byte(`{"limit":99999,"max_wait_ms":1500}`), &req); err != nil {
		t.Fatal(err)
	}
	b = boundedConsumeReq(req)
	if b.MaxWaitMS == nil || *b.MaxWaitMS != 1500 {
		t.Fatal(b)
	}
	if b.Limit != 5000 {
		t.Fatal(b.Limit)
	}
	if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
		t.Fatal(err)
	}
	if boundedConsumeReq(req).MaxWaitMS != nil {
		t.Fatal("unset wait lost default")
	}
}

func TestServiceDecodeAvroKeysValuesFilterMaskThenPreview(t *testing.T) {
	schema, err := ParseAvroSchema(`"string"`)
	if err != nil {
		t.Fatal(err)
	}
	framed := append(binary.BigEndian.AppendUint32([]byte{0}, 1), []byte{6, 'k', 'e', 'y'}...)
	raw := RawConsume{Messages: []RawMessage{{Partition: 0, Offset: 4, Key: framed, Value: framed, Headers: []RawHeader{{Key: "null", Value: nil}, {Key: "invalid", Value: []byte{0xff}}}, Size: 29}}, Partitions: []PartitionRange{{Partition: 0, Low: 0, High: 5}}, Truncated: true}
	result := decodeBatch(raw, ConsumeReq{Decode: Avro}, map[int32]*ParsedAvroSchema{1: schema}, false)
	if len(result.Messages) != 1 || result.Messages[0].Key.Format != "avro" || result.Messages[0].Value.Format != "avro" || result.Messages[0].Key.Text != `"key"` || result.Messages[0].Value.SchemaID == nil || *result.Messages[0].Value.SchemaID != 1 {
		t.Fatal(result)
	}
	if result.Messages[0].Headers[0].Value != "" || result.Messages[0].Headers[1].Value != "�" || result.Messages[0].SizeBytes != 29 || !result.Truncated || len(result.Partitions) != 1 {
		t.Fatal(result)
	}
	result = decodeBatch(raw, ConsumeReq{Decode: UTF8}, map[int32]*ParsedAvroSchema{1: schema}, false)
	if result.Messages[0].Key.Format != "avro" || result.Messages[0].Value.Format == "avro" {
		t.Fatal("key always tries Avro; explicit UTF8 value does not")
	}
	result = decodeBatch(raw, ConsumeReq{Decode: Avro}, nil, false)
	if result.Messages[0].Key.Format != "hex" || result.Messages[0].Value.Format != "hex" {
		t.Fatal("source missing schema fallback changed", result)
	}
	empty := ""
	result = decodeBatch(RawConsume{Messages: []RawMessage{{Value: nil}, {Value: []byte{}}}}, ConsumeReq{ValueFilter: &empty}, nil, false)
	if len(result.Messages) != 1 {
		t.Fatal("empty filter must still exclude absent values", result)
	}
}

func TestServiceConsumeActualPacketFiltersBeforeMaskAndKeepsRawOffWire(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	value := []byte(`{"email":"fixture@example.com","padding":"` + strings.Repeat("x", 2600) + `"}`)
	batch := kafkaFixtureBatch(0, 0, []kmsg.Record{{Key: []byte("key@example.com"), Value: value, Headers: []kmsg.Header{{Key: "contact", Value: []byte("header@example.com")}}}})
	peer := kafkaConsumePeer(t, batch, 1)
	cluster := serviceCluster(t, svc, user, peer.Address())
	filter := "FIXTURE@EXAMPLE.COM"
	masked := true
	wait := uint64(1000)
	result, err := svc.ConsumeWith(context.Background(), cluster.ID, "fixture", ConsumeReq{Limit: 1, Start: StartPosition{Type: "beginning"}, Decode: Auto, ValueFilter: &filter, Mask: &masked, MaxWaitMS: &wait}, ConsumeOpts{Preview: true})
	if err != nil || len(result.Messages) != 1 {
		t.Fatal(result, err)
	}
	message := result.Messages[0]
	if !result.Masked || message.Key.RawBase64 != nil || message.Value.RawBase64 != nil || !message.Value.Truncated || len(message.Value.Text) > PreviewBytes {
		t.Fatal("masked raw bytes or oversized preview escaped", result)
	}
	if strings.Contains(message.Key.Text, "example.com") || strings.Contains(message.Value.Text, "example.com") || strings.Contains(message.Headers[0].Value, "example.com") {
		t.Fatal("masking did not cover full key/value/header")
	}
	if message.Headers[0].Value != "[redacted]" || message.SizeBytes < uint64(len(value)) {
		t.Fatal(message.Headers, message.SizeBytes)
	}
}
