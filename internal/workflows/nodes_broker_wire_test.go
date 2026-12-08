package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/twmb/franz-go/pkg/kmsg"
	"hash/crc32"
	"otto/internal/brokers"
	"otto/internal/brokersrepo"
	"otto/internal/secrets"
	"strings"
	"sync"
	"testing"
	"time"
)

func workflowKafkaBatch(first, last int64, records []kmsg.Record) []byte {
	var bytes []byte
	for _, r := range records {
		// A captured record may already have a multi-byte length varint. Start
		// from the one-byte zero prefix before measuring only its body again.
		r.Length = 0
		wire := r.AppendTo(nil)
		r.Length = int32(len(wire) - 1)
		bytes = r.AppendTo(bytes)
	}
	b := kmsg.RecordBatch{FirstOffset: first, PartitionLeaderEpoch: 0, Magic: 2, LastOffsetDelta: int32(last - first), FirstTimestamp: 1700000000000, MaxTimestamp: 1700000000000, ProducerID: -1, ProducerEpoch: -1, FirstSequence: -1, NumRecords: int32(len(records)), Records: bytes}
	b.Length = int32(49 + len(bytes))
	wire := b.AppendTo(nil)
	b.CRC = int32(crc32.Checksum(wire[21:], crc32.MakeTable(crc32.Castagnoli)))
	return b.AppendTo(nil)
}
func workflowKafkaConsumePeer(t *testing.T, batch []byte, high int64, beforeFetch func(), pause ...time.Duration) *workflowKafkaPeer {
	var peer *workflowKafkaPeer
	peer = newWorkflowKafkaPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				target := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := high
					if p.Timestamp == -2 {
						offset = 0
					}
					target.Partitions = append(target.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, target)
			}
			return out, nil
		case *kmsg.FetchRequest:
			if r.Version >= 13 && r.Topics[0].TopicID != workflowKafkaTopicID {
				return nil, fmt.Errorf("fetch topic ID differs")
			}
			if beforeFetch != nil {
				beforeFetch()
			}
			if len(pause) > 0 {
				time.Sleep(pause[0])
			}
			if r.ReplicaID != -1 || r.MaxBytes != 8*1024*1024 || r.MaxWaitMillis != 500 || r.IsolationLevel != 0 || len(r.Topics) != 1 {
				return nil, fmt.Errorf("source fetch settings differ")
			}
			for _, p := range r.Topics[0].Partitions {
				if p.PartitionMaxBytes != 1024*1024 {
					return nil, fmt.Errorf("per-partition fetch bound differs")
				}
			}
			out := kmsg.NewPtrFetchResponse()
			out.Topics = []kmsg.FetchResponseTopic{{Topic: "fixture", TopicID: workflowKafkaTopicID, Partitions: []kmsg.FetchResponseTopicPartition{{Partition: 0, HighWatermark: high, LogStartOffset: 0, LastStableOffset: high, RecordBatches: batch}}}}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected consume API %d", req.Key())
	})
	return peer
}

func TestWorkflowBrokerPeekActualEncodedPeerAndOwnedService(t *testing.T) {
	s, store, _, _ := workflowService(t)
	actual, e := brokers.NewService(brokersrepo.NewClusters(store.db), secrets.NewFileStore(t.TempDir()), brokers.ServiceOptions{Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Brokers = actual
	t.Cleanup(func() { s.Close(); actual.Close() })
	batch := workflowKafkaBatch(0, 0, []kmsg.Record{{Key: []byte("key"), Value: []byte(`{"answer":42}`)}})
	peer := workflowKafkaConsumePeer(t, batch, 1, nil)
	cluster, e := actual.CreateCluster(context.Background(), nil, "u", brokers.UpsertClusterReq{Name: "private encoded peer", BootstrapServers: peer.Address(), SecurityProtocol: brokers.Plaintext})
	if e != nil {
		t.Fatal(e)
	}
	params, _ := json.Marshal(map[string]any{"cluster_id": cluster.ID, "topic": "fixture"})
	wf, e := store.Create(context.Background(), "w", "Actual Broker", "", "", Graph{Nodes: []Node{{ID: "peek", Kind: "broker_peek", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	admitted, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, admitted.ID)
	var out struct {
		Topic    string
		Count    int
		Messages []struct {
			Partition   int32
			Offset      int64
			TimestampMS *int64 `json:"timestamp_ms"`
			Key, Value  *string
		}
	}
	if got.Status != RunSuccess || json.Unmarshal(got.Nodes[0].Output, &out) != nil || out.Topic != "fixture" || out.Count != 1 || len(out.Messages) != 1 || out.Messages[0].Partition != 0 || out.Messages[0].Offset != 0 || out.Messages[0].TimestampMS == nil || *out.Messages[0].TimestampMS != 1700000000000 || out.Messages[0].Key == nil || *out.Messages[0].Key != "key" || out.Messages[0].Value == nil || !strings.Contains(*out.Messages[0].Value, `"answer"`) {
		t.Fatal(got, string(got.Nodes[0].Output))
	}
	if peer.count(18) < 1 || peer.count(3) < 1 || peer.count(2) < 1 || peer.count(1) < 1 {
		t.Fatal("actual wire path not exercised", peer.count(18), peer.count(3), peer.count(2), peer.count(1))
	}
}

func TestWorkflowBrokerPeekCloseJoinsActualBlockedConsume(t *testing.T) {
	s, store, _, _ := workflowService(t)
	actual, e := brokers.NewService(brokersrepo.NewClusters(store.db), secrets.NewFileStore(t.TempDir()), brokers.ServiceOptions{Lifecycle: context.Background()})
	if e != nil {
		t.Fatal(e)
	}
	s.o.Brokers = actual
	t.Cleanup(func() { s.Close(); actual.Close() })
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	peer := workflowKafkaConsumePeer(t, nil, 1, func() { once.Do(func() { close(entered) }); <-release })
	// The peer callback belongs to the fixture, separately released before peer
	// cleanup. Service.Close must join its actual Consume without waiting for it.
	defer close(release)
	cluster, e := actual.CreateCluster(context.Background(), nil, "u", brokers.UpsertClusterReq{Name: "private blocked encoded peer", BootstrapServers: peer.Address(), SecurityProtocol: brokers.Plaintext})
	if e != nil {
		t.Fatal(e)
	}
	params, _ := json.Marshal(map[string]any{"cluster_id": cluster.ID, "topic": "fixture"})
	wf, e := store.Create(context.Background(), "w", "Blocked Broker", "", "", Graph{Nodes: []Node{{ID: "peek", Kind: "broker_peek", Params: params}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	admitted, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("actual fetch did not reach peer")
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("workflow Close did not join actual blocked broker Consume")
	}
	s.mu.Lock()
	active, owned := len(s.active), s.owned[admitted.ID]
	s.mu.Unlock()
	if active != 0 || owned {
		t.Fatal("broker driver outlived Close", active, owned)
	}
	// The borrowed broker runtime still exists after workflows close; it was not
	// closed by the node or Service. A separate genuine profile operation can use its admission fence.
	if _, e := actual.GetCluster(context.Background(), cluster.ID); e != nil {
		t.Fatal("workflow closed borrowed broker owner", e)
	}
}
