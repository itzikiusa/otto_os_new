package brokers

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceKafkaBatchWatermarksResolvesEverythingInTwoPasses(t *testing.T) {
	f := &kafkaWatermarkFixture{lows: map[TopicPartition]int64{}, highs: map[TopicPartition]int64{}}
	parts := make([]TopicPartition, 600)
	for p := range parts {
		topic := "a"
		if p%2 == 1 {
			topic = "b"
		}
		key := TopicPartition{Topic: topic, Partition: int32(p)}
		parts[p] = key
		f.lows[key] = int64(p)
		f.highs[key] = int64(p)*10 + 5
	}
	got := batchWatermarksUntil(context.Background(), f, parts, time.Now().Add(time.Second))
	if len(got) != 600 {
		t.Fatal(len(got))
	}
	if got[TopicPartition{Topic: "a", Partition: 4}] != (KafkaWatermark{4, 45}) {
		t.Fatal(got)
	}
	if got[TopicPartition{Topic: "b", Partition: 599}] != (KafkaWatermark{599, 5995}) {
		t.Fatal(got)
	}
	if f.batchCalls != 2 {
		t.Fatal(f.batchCalls)
	}
	if len(f.fallbackCalls) != 0 {
		t.Fatal(f.fallbackCalls)
	}
}
func TestSourceKafkaBatchWatermarksFallsBackOnlyUnresolvedPartitions(t *testing.T) {
	f := &kafkaWatermarkFixture{lows: map[TopicPartition]int64{}, highs: map[TopicPartition]int64{}, fallback: map[TopicPartition]KafkaWatermark{}}
	key := func(p int32) TopicPartition { return TopicPartition{Topic: "t", Partition: p} }
	for p := int32(0); p < 4; p++ {
		f.lows[key(p)] = 0
		f.highs[key(p)] = 100
	}
	f.lows[key(4)] = 1
	f.highs[key(5)] = 9
	f.fallback[key(4)] = KafkaWatermark{1, 44}
	f.fallback[key(5)] = KafkaWatermark{2, 55}
	var parts []TopicPartition
	for p := int32(0); p < 7; p++ {
		parts = append(parts, key(p))
	}
	got := batchWatermarksUntil(context.Background(), f, parts, time.Now().Add(time.Second))
	if got[key(0)] != (KafkaWatermark{0, 100}) {
		t.Fatal(got)
	}
	if got[key(4)] != (KafkaWatermark{1, 44}) {
		t.Fatal(got)
	}
	if got[key(5)] != (KafkaWatermark{2, 55}) {
		t.Fatal(got)
	}
	if _, ok := got[key(6)]; ok {
		t.Fatal(got)
	}
	sort.Slice(f.fallbackCalls, func(i, j int) bool { return f.fallbackCalls[i].Partition < f.fallbackCalls[j].Partition })
	if !reflect.DeepEqual(f.fallbackCalls, []TopicPartition{key(4), key(5), key(6)}) {
		t.Fatal(f.fallbackCalls)
	}
}
func TestSourceKafkaBatchWatermarksWholeFailureUsesFanout(t *testing.T) {
	key := func(p int32) TopicPartition { return TopicPartition{Topic: "t", Partition: p} }
	f := &kafkaWatermarkFixture{batchFailure: true, fallback: map[TopicPartition]KafkaWatermark{}}
	var parts []TopicPartition
	for p := int32(0); p < 40; p++ {
		parts = append(parts, key(p))
		f.fallback[key(p)] = KafkaWatermark{0, int64(p)}
	}
	got := batchWatermarksUntil(context.Background(), f, parts, time.Now().Add(time.Second))
	if len(got) != 40 {
		t.Fatal(len(got))
	}
	if got[key(39)] != (KafkaWatermark{0, 39}) {
		t.Fatal(got)
	}
	if len(f.fallbackCalls) != 40 {
		t.Fatal(f.fallbackCalls)
	}
	f = &kafkaWatermarkFixture{lows: map[TopicPartition]int64{key(0): -2}, highs: map[TopicPartition]int64{key(0): -1}}
	got = batchWatermarksUntil(context.Background(), f, []TopicPartition{key(0)}, time.Now().Add(time.Second))
	if len(got) != 0 {
		t.Fatal(got)
	}
	if len(f.fallbackCalls) != 1 {
		t.Fatal(f.fallbackCalls)
	}
	f = &kafkaWatermarkFixture{}
	got = batchWatermarksUntil(context.Background(), f, nil, time.Now().Add(time.Second))
	if len(got) != 0 {
		t.Fatal(got)
	}
	if f.batchCalls != 0 {
		t.Fatal(f.batchCalls)
	}
}

type sourceSlowWatermarks struct{ calls atomic.Int32 }

func (*sourceSlowWatermarks) offsetsFor(context.Context, []TopicPartition, int64) (map[TopicPartition]int64, error) {
	return nil, fmt.Errorf("owned fixture timeout")
}
func (s *sourceSlowWatermarks) watermarks(ctx context.Context, _ TopicPartition) (KafkaWatermark, error) {
	s.calls.Add(1)
	<-ctx.Done()
	return KafkaWatermark{}, ctx.Err()
}
func TestSourceKafkaWatermarkDeadlineStopsSchedulingFallbackPartitions(t *testing.T) {
	f := &sourceSlowWatermarks{}
	parts := make([]TopicPartition, 600)
	for i := range parts {
		parts[i] = TopicPartition{Topic: "t", Partition: int32(i)}
	}
	got := batchWatermarksUntil(context.Background(), f, parts, time.Now().Add(30*time.Millisecond))
	if len(got) != 0 {
		t.Fatal(got)
	}
	if f.calls.Load() > 16 {
		t.Fatal("deadline started another wave", f.calls.Load())
	}
	before := f.calls.Load()
	got = batchWatermarksUntil(context.Background(), f, parts, time.Now())
	if len(got) != 0 {
		t.Fatal(got)
	}
	if f.calls.Load() != before {
		t.Fatal(before, f.calls.Load())
	}
}

func TestSourceKafkaAdminAndProducerAppearOnlyOnFirstUse(t *testing.T) {
	c := kafkaRuntimeFixture(t)
	if c.admin != nil || c.producer != nil {
		t.Fatal("eager roles")
	}
	p, e := c.producerClient()
	if e != nil {
		t.Fatal(e)
	}
	if c.admin != nil {
		t.Fatal("producing built admin")
	}
	p2, e := c.producerClient()
	if e != nil || p != p2 {
		t.Fatal("producer identity changed", e)
	}
	a, e := c.adminClient()
	if e != nil {
		t.Fatal(e)
	}
	a2, e := c.adminClient()
	if e != nil || a != a2 {
		t.Fatal("admin identity changed", e)
	}
}
func TestSourceKafkaPooledPeekConsumerConfigAccepted(t *testing.T) {
	c := kafkaRuntimeFixture(t)
	lease, e := c.leasePeek()
	if e != nil {
		t.Fatal(e)
	}
	lease.Close()
}
func TestSourceKafkaGroupDescribeReusesOneConsumerPerGroup(t *testing.T) {
	c := kafkaRuntimeFixture(t)
	first, e := c.leaseGroup("orders")
	if e != nil {
		t.Fatal(e)
	}
	identity := first.client
	first.Close()
	again, e := c.leaseGroup("orders")
	if e != nil || again.client != identity {
		t.Fatal("describe-reset-describe did not reuse", e)
	}
	again.Close()
	// A failed operation does not alter the lease's return path.
	failed, e := c.leaseGroup("orders")
	if e != nil {
		t.Fatal(e)
	}
	operation := func() error { defer failed.Close(); return fmt.Errorf("boom") }
	if e = operation(); e == nil {
		t.Fatal("fixture unexpectedly succeeded")
	}
	again, e = c.leaseGroup("orders")
	if e != nil || again.client != identity {
		t.Fatal("failure discarded group handle", e)
	}
	again.Close()
	for _, g := range []string{"a", "b", "c", "d"} {
		lease, e := c.leaseGroup(g)
		if e != nil {
			t.Fatal(e)
		}
		lease.Close()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.groups) != 4 {
		t.Fatal(len(c.groups))
	}
	for _, g := range c.groups {
		if g.group == "orders" {
			t.Fatal("least recently used was not evicted")
		}
	}
}
