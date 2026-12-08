package brokers

import (
	"bytes"
	"context"
	"errors"
	"github.com/twmb/franz-go/pkg/kmsg"
	"hash/crc32"
	"net"
	"reflect"
	"sync"
	"testing"
	"time"
)

func kafkaPeerRecord(t *testing.T, r *kmsg.ProduceRequest) kmsg.Record {
	t.Helper()
	if r.Acks != -1 || r.TimeoutMillis != 30000 || r.TransactionID != nil || len(r.Topics) != 1 || len(r.Topics[0].Partitions) != 1 {
		t.Fatal("source produce request settings")
	}
	raw := r.Topics[0].Partitions[0].Records
	var b kmsg.RecordBatch
	if e := b.ReadFrom(raw); e != nil {
		t.Fatal(e)
	}
	if b.NumRecords != 1 || b.Attributes&7 != 0 || b.ProducerID != -1 || uint32(b.CRC) != crc32.Checksum(raw[21:], crc32.MakeTable(crc32.Castagnoli)) {
		t.Fatal("batch/CRC/idempotence mismatch")
	}
	var record kmsg.Record
	if e := record.ReadFrom(b.Records); e != nil {
		t.Fatal(e)
	}
	return record
}
func kafkaPeerProduceResponse(req *kmsg.ProduceRequest) *kmsg.ProduceResponse {
	r := kmsg.NewPtrProduceResponse()
	for _, topic := range req.Topics {
		out := kmsg.ProduceResponseTopic{Topic: topic.Topic}
		for _, p := range topic.Partitions {
			out.Partitions = append(out.Partitions, kmsg.ProduceResponseTopicPartition{Partition: p.Partition, BaseOffset: 42})
		}
		r.Topics = append(r.Topics, out)
	}
	return r
}

func TestKafkaProduceActualWireNullableAndHeaders(t *testing.T) {
	var mu sync.Mutex
	var records []kmsg.Record
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(r kmsg.Request) (kmsg.Response, error) {
		switch req := r.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ProduceRequest:
			record := kafkaPeerRecord(t, req)
			mu.Lock()
			records = append(records, record)
			mu.Unlock()
			return kafkaPeerProduceResponse(req), nil
		}
		t.Errorf("unexpected API %d", r.Key())
		return r.ResponseKind(), nil
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	empty := ""
	for _, req := range []ProduceReq{{Value: ""}, {Key: &empty, Value: "", ValueBase64: true}, {Value: "AP8=", ValueBase64: true, Headers: []MessageHeader{{Key: "x", Value: "one"}, {Key: "x", Value: "two"}}}} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		r, e := c.Produce(ctx, "fixture", req)
		cancel()
		if e != nil || r.Partition != 0 || r.Offset != 42 {
			t.Fatal(r, e)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(records) != 3 || records[0].Value != nil || records[0].Key != nil || records[1].Value == nil || records[1].Key == nil || len(records[1].Value) != 0 || len(records[1].Key) != 0 {
		t.Fatal("tombstone/present empty collapsed")
	}
	if !bytes.Equal(records[2].Value, []byte{0, 255}) || !reflect.DeepEqual(records[2].Headers, []kmsg.Header{{Key: "x", Value: []byte("one")}, {Key: "x", Value: []byte("two")}}) {
		t.Fatal("binary/header order changed")
	}
}

func TestKafkaAdmittedProduceSurvivesCallerCancellation(t *testing.T) {
	sent := make(chan struct{})
	ack := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(ack) })
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ProduceRequest:
			close(sent)
			<-ack
			return kafkaPeerProduceResponse(r), nil
		}
		return req.ResponseKind(), nil
	})
	c, e := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := c.ProduceRaw(ctx, "fixture", nil, nil, []byte("payload"), []RawHeader{{Key: "x", Value: nil}, {Key: "x", Value: []byte{}}})
		done <- e
	}()
	select {
	case <-sent:
	case <-time.After(2 * time.Second):
		t.Fatal("record never admitted")
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("caller blocked after cancellation")
	}
	if n, _ := c.admission.snapshot(); n != 1 {
		t.Fatal("admitted record retracted")
	}
	once.Do(func() { close(ack) })
	deadline := time.Now().Add(time.Second)
	for {
		n, b := c.admission.snapshot()
		if n == 0 && b == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delivery did not release admission")
		}
		time.Sleep(time.Millisecond)
	}
	if peer.count(0) != 1 {
		t.Fatal("canceled record re-enqueued")
	}
}

func TestKafkaQueueAdmissionUsesPayloadOnlyAndSourceDeadline(t *testing.T) {
	q := newKafkaAdmission()
	q.maxRecords = 1
	q.maxBytes = 2
	now := time.Unix(0, 0)
	q.now = func() time.Time { return now }
	var waits []time.Duration
	q.wait = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		now = now.Add(d)
		return nil
	}
	release, e := q.reserve(context.Background(), 2)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = q.reserve(context.Background(), 1); !errors.Is(e, errKafkaQueueFull) {
		t.Fatal(e)
	}
	if len(waits) != 150 {
		t.Fatal("source15s/100ms admission", len(waits))
	}
	for _, d := range waits {
		if d != 100*time.Millisecond {
			t.Fatal(d)
		}
	}
	release()
	release()
	if n, b := q.snapshot(); n != 0 || b != 0 {
		t.Fatal("reservation not exactly once")
	}
	if _, e = q.reserve(context.Background(), 0); e != nil {
		t.Fatal("tombstone admission", e)
	}
}

func TestKafkaSocketDeadlineClamp(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	captured := &kafkaDeadlineCapture{Conn: a}
	c := &kafkaSocketConn{Conn: captured}
	now := time.Now()
	if e := c.SetReadDeadline(now.Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if captured.read.Before(now.Add(9*time.Second)) || captured.read.After(now.Add(11*time.Second)) {
		t.Fatal("source10s read deadline")
	}
	short := now.Add(time.Second)
	c.SetReadDeadline(short)
	if captured.read != short {
		t.Fatal("shorter deadline extended")
	}
	c.SetReadDeadline(time.Time{})
	if !captured.read.IsZero() {
		t.Fatal("deadline reset")
	}
}

type kafkaDeadlineCapture struct {
	net.Conn
	read time.Time
}

func (c *kafkaDeadlineCapture) SetReadDeadline(d time.Time) error { c.read = d; return nil }
