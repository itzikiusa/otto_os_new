package brokers

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/brokersrepo"
	"otto/internal/state"
)

type replayWireFixture struct {
	svc           *Service
	cluster       BrokerCluster
	user          string
	mu            sync.Mutex
	serial        int
	topics        map[string][]kmsg.Record
	store         *state.Store
	beforeProduce func()
}

func newReplayWireFixture(t *testing.T) *replayWireFixture {
	t.Helper()
	svc, user, store := brokerServiceFixtureStore(t)
	svc.options.Ops = brokersrepo.NewOps(store)
	svc.options.Audit = brokersrepo.NewAudit(store)
	f := &replayWireFixture{svc: svc, user: user, store: store, topics: make(map[string][]kmsg.Record)}
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := peer.metadata()
			md.Topics = nil
			names := make([]string, 0, len(f.topics))
			for name := range f.topics {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				md.Topics = append(md.Topics, kmsg.MetadataResponseTopic{Topic: kmsg.StringPtr(name), Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}}})
			}
			return md, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				item := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					offset := int64(len(f.topics[topic.Topic]))
					if partition.Timestamp == -2 {
						offset = 0
					}
					item.Partitions = append(item.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: partition.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, item)
			}
			return out, nil
		case *kmsg.FetchRequest:
			out := kmsg.NewPtrFetchResponse()
			for _, topic := range r.Topics {
				item := kmsg.FetchResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					records := f.topics[topic.Topic]
					var batch []byte
					if len(records) > 0 {
						batch = kafkaFixtureBatch(0, int64(len(records)-1), records)
					}
					item.Partitions = append(item.Partitions, kmsg.FetchResponseTopicPartition{Partition: partition.Partition, HighWatermark: int64(len(records)), LastStableOffset: int64(len(records)), RecordBatches: batch})
				}
				out.Topics = append(out.Topics, item)
			}
			return out, nil
		case *kmsg.ProduceRequest:
			if f.beforeProduce != nil {
				f.beforeProduce()
			}
			record := kafkaPeerRecord(t, r)
			name := r.Topics[0].Topic
			record.OffsetDelta = int32(len(f.topics[name]))
			f.topics[name] = append(f.topics[name], record)
			out := kafkaPeerProduceResponse(r)
			out.Topics[0].Partitions[0].BaseOffset = int64(record.OffsetDelta)
			return out, nil
		}
		return nil, fmt.Errorf("unexpected replay wire API %d", req.Key())
	})
	f.cluster = serviceCluster(t, svc, user, peer.Address())
	return f
}
func (f *replayWireFixture) one(t *testing.T, key, value []byte, headers []RawHeader, transform *ReplayTransform) (RawMessage, ReplayResp) {
	t.Helper()
	f.mu.Lock()
	id := f.serial
	f.serial++
	source, target := fmt.Sprintf("source-%d", id), fmt.Sprintf("target-%d", id)
	record := kmsg.Record{Key: key, Value: value}
	for _, header := range headers {
		record.Headers = append(record.Headers, kmsg.Header{Key: header.Key, Value: header.Value})
	}
	f.topics[source] = []kmsg.Record{record}
	f.topics[target] = []kmsg.Record{}
	f.mu.Unlock()
	response, err := f.svc.Replay(context.Background(), f.cluster.ID, ReplayReq{SourceTopic: source, TargetTopic: target, Selector: ReplaySelector{Type: "latest", Count: 1}, Transform: transform}, f.user)
	if err != nil || response.Error != nil || response.Count != 1 || !response.EvidenceSaved {
		t.Fatal(response, err)
	}
	lease, err := f.svc.clientFor(context.Background(), f.cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	wait := uint64(3000)
	raw, err := lease.Client().ConsumeRaw(context.Background(), target, ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 1, MaxWaitMS: &wait})
	if err != nil || len(raw.Messages) != 1 {
		t.Fatal(raw, err)
	}
	return raw.Messages[0], response
}
func TestSourceReplayWirePreservesNullableHeadersWithTextTransform(t *testing.T) {
	f := newReplayWireFixture(t)
	header := [2]string{"replace", "updated"}
	actual, _ := f.one(t, []byte("key"), []byte("value"), []RawHeader{{Key: "replace", Value: []byte{255}}, {Key: "x-null", Value: nil}, {Key: "x-empty", Value: []byte{}}}, &ReplayTransform{AddHeader: &header})
	if len(actual.Headers) != 3 || string(actual.Headers[0].Value) != "updated" {
		t.Fatal(actual.Headers)
	}
	if actual.Headers[1].Value != nil {
		t.Fatal("null header changed")
	}
	if actual.Headers[2].Value == nil || len(actual.Headers[2].Value) != 0 {
		t.Fatal("present empty header changed")
	}
}
func TestSourceReplayWirePreservesBinaryKeyPayloadAndHeaders(t *testing.T) {
	f := newReplayWireFixture(t)
	key, value, headers := []byte{255, 0, 128}, []byte{255, 0, 129}, []RawHeader{{Key: "x-binary", Value: []byte{255, 0, 130}}}
	actual, _ := f.one(t, key, value, headers, nil)
	if !reflect.DeepEqual(actual.Key, key) {
		t.Fatal(actual.Key)
	}
	if !reflect.DeepEqual(actual.Value, value) {
		t.Fatal(actual.Value)
	}
	if !reflect.DeepEqual(actual.Headers, headers) {
		t.Fatal(actual.Headers)
	}
}
func TestSourceReplayWireTombstoneDiffersFromPresentEmpty(t *testing.T) {
	f := newReplayWireFixture(t)
	for _, value := range [][]byte{nil, {}} {
		actual, _ := f.one(t, []byte("key"), value, nil, nil)
		if !reflect.DeepEqual(actual.Value, value) {
			t.Fatal(actual.Value, value)
		}
	}
}
func TestSourceReplayWireTextTransformChangesOnlyChosenBytes(t *testing.T) {
	f := newReplayWireFixture(t)
	key, header := "new-key", [2]string{"override", "new-value"}
	actual, _ := f.one(t, []byte{255}, []byte{128, 0}, []RawHeader{{Key: "override", Value: []byte{255}}, {Key: "preserve", Value: []byte{254, 0}}}, &ReplayTransform{SetKey: &key, AddHeader: &header})
	if string(actual.Key) != "new-key" {
		t.Fatal(actual.Key)
	}
	if !reflect.DeepEqual(actual.Value, []byte{128, 0}) {
		t.Fatal(actual.Value)
	}
	if !reflect.DeepEqual(actual.Headers, []RawHeader{{Key: "override", Value: []byte("new-value")}, {Key: "preserve", Value: []byte{254, 0}}}) {
		t.Fatal(actual.Headers)
	}
}
func TestSourceReplayWireUnicodePreviewPreservesOriginalKey(t *testing.T) {
	f := newReplayWireFixture(t)
	for _, key := range []string{strings.Repeat("a", 63) + "é", strings.Repeat("é", 40), "", strings.Repeat("a", 64)} {
		actual, response := f.one(t, []byte(key), []byte("value"), nil, nil)
		if !reflect.DeepEqual(actual.Key, []byte(key)) {
			t.Fatal(actual.Key)
		}
		if response.Count != 1 {
			t.Fatal(response.Count)
		}
		preview := response.Evidence[0].KeyPreview
		if preview == nil || utf8.RuneCountInString(*preview) > 65 {
			t.Fatal(preview)
		}
		if len(key) <= 64 && *preview != key {
			t.Fatal(*preview, key)
		}
	}
}
func TestSourcePublicProduceWireEmptyTextIsTombstoneAndBase64EmptyPresent(t *testing.T) {
	f := newReplayWireFixture(t)
	f.mu.Lock()
	f.topics["public-produce"] = []kmsg.Record{}
	f.mu.Unlock()
	lease, err := f.svc.clientFor(context.Background(), f.cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	partition, key := int32(0), "key"
	for _, base64 := range []bool{false, true} {
		if _, err = lease.Client().Produce(context.Background(), "public-produce", ProduceReq{Partition: &partition, Key: &key, Value: "", ValueBase64: base64, Confirm: true}); err != nil {
			t.Fatal(err)
		}
	}
	wait := uint64(3000)
	raw, err := lease.Client().ConsumeRaw(context.Background(), "public-produce", ConsumeReq{Start: StartPosition{Type: "beginning"}, Limit: 2, MaxWaitMS: &wait})
	if err != nil || len(raw.Messages) != 2 {
		t.Fatal(raw, err)
	}
	if raw.Messages[0].Value != nil {
		t.Fatal("text empty was not tombstone")
	}
	if raw.Messages[1].Value == nil || len(raw.Messages[1].Value) != 0 {
		t.Fatal("base64 present empty was lost")
	}
}
