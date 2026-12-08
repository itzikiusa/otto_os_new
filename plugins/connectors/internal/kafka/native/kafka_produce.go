package native

import (
	"context"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/twmb/franz-go/pkg/kgo"
	"sync"
	"time"
)

type RawHeader struct {
	Key   string `json:"key"`
	Value []byte `json:"value"`
}

var errKafkaQueueFull = core.Error{Kind: core.Upstream, Detail: "kafka: Message production error: QueueFull (Local: Queue full)"}

type kafkaAdmission struct {
	mu                                   sync.Mutex
	records, bytes, maxRecords, maxBytes int64
	now                                  func() time.Time
	wait                                 func(context.Context, time.Duration) error
}

func newKafkaAdmission() *kafkaAdmission {
	return &kafkaAdmission{maxRecords: 100_000, maxBytes: 1 << 30, now: time.Now, wait: func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}}
}
func (q *kafkaAdmission) snapshot() (int64, int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.records, q.bytes
}
func (q *kafkaAdmission) reserve(ctx context.Context, size int64) (func(), error) {
	deadline := q.now().Add(15 * time.Second)
	for {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		q.mu.Lock()
		if q.records < q.maxRecords && size <= q.maxBytes-q.bytes {
			q.records++
			q.bytes += size
			q.mu.Unlock()
			var once sync.Once
			return func() { once.Do(func() { q.mu.Lock(); q.records--; q.bytes -= size; q.mu.Unlock() }) }, nil
		}
		q.mu.Unlock()
		remaining := deadline.Sub(q.now())
		if remaining <= 0 {
			return nil, errKafkaQueueFull
		}
		if e := q.wait(ctx, min(remaining, 100*time.Millisecond)); e != nil {
			return nil, e
		}
	}
}

func ownedKafkaBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}
func (c *KafkaClient) Produce(ctx context.Context, topic string, req ProduceReq) (ProduceResp, error) {
	var value, key []byte
	var e error
	if req.ValueBase64 {
		value, e = decodeStandardBase64(req.Value)
		if e != nil {
			return ProduceResp{}, core.Error{Kind: core.Invalid, Detail: "value base64: " + e.Error()}
		}
		if value == nil {
			value = []byte{}
		}
	} else if req.Value != "" {
		value = []byte(req.Value)
	}
	if req.Key != nil {
		if req.KeyBase64 {
			key, e = decodeStandardBase64(*req.Key)
			if e != nil {
				return ProduceResp{}, core.Error{Kind: core.Invalid, Detail: "key base64: " + e.Error()}
			}
		} else {
			key = []byte(*req.Key)
		}
		if key == nil {
			key = []byte{}
		}
	}
	headers := make([]RawHeader, len(req.Headers))
	for i, h := range req.Headers {
		headers[i] = RawHeader{h.Key, []byte(h.Value)}
	}
	return c.ProduceRaw(ctx, topic, req.Partition, key, value, headers)
}

func (c *KafkaClient) ProduceRaw(parent context.Context, topic string, partition *int32, key, value []byte, headers []RawHeader) (ProduceResp, error) {
	ctx, done, e := c.operation(parent, 0)
	if e != nil {
		return ProduceResp{}, e
	}
	defer done()
	producer, e := c.producerClient()
	if e != nil {
		return ProduceResp{}, e
	}
	p := int32(-1)
	if partition != nil {
		p = *partition
	}
	if p < -1 {
		return ProduceResp{}, core.Error{Kind: core.Upstream, Detail: "kafka: Message production error: UnknownPartition (Local: Unknown partition)"}
	}
	release, e := c.admission.reserve(ctx, int64(len(value)))
	if e != nil {
		return ProduceResp{}, e
	}
	record := &kgo.Record{Topic: topic, Partition: p, Key: ownedKafkaBytes(key), Value: ownedKafkaBytes(value), Headers: make([]kgo.RecordHeader, len(headers))}
	for i, h := range headers {
		record.Headers[i] = kgo.RecordHeader{Key: h.Key, Value: ownedKafkaBytes(h.Value)}
	}
	type delivery struct {
		result ProduceResp
		err    error
	}
	promise := make(chan delivery, 1)
	// The generation owns delivery. Canceling the waiting HTTP caller must not
	// cancel/retract an admitted record or block the callback's bounded promise.
	producer.Produce(c.ctx, record, func(r *kgo.Record, e error) {
		release()
		promise <- delivery{ProduceResp{Partition: r.Partition, Offset: r.Offset}, e}
	})
	select {
	case <-ctx.Done():
		return ProduceResp{}, ctx.Err()
	case d := <-promise:
		return d.result, d.err
	}
}
