package brokers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/brokersrepo"
	"otto/internal/core"
)

func TestSourceServiceResetBlockedReason(t *testing.T) {
	if resetBlockedReason("g", "Empty") != nil {
		t.Fatal("empty group blocked")
	}
	if resetBlockedReason("g", "dead") != nil {
		t.Fatal("dead group blocked")
	}
	if value := resetBlockedReason("orders", "Stable"); value == nil || *value != "consumer group orders is Stable; stop its consumers first" {
		t.Fatal(value)
	}
	if resetBlockedReason("g", "PreparingRebalance") == nil {
		t.Fatal("live group permitted")
	}
	if value := resetBlockedReason("g", " "); value == nil || *value != "consumer group g is in an unknown state; stop its consumers first" {
		t.Fatal(value)
	}
}
func TestSourceServiceResetFailureNamesPartialOutcome(t *testing.T) {
	failure := &ResetFailure{Error: core.Error{Kind: core.Upstream, Detail: "Broker: Topic authorization failed"}, PartitionErrors: []PartitionError{{Topic: "payments", Partition: 2, Error: "Broker: Topic authorization failed"}}}
	message := failure.IntoError().Error()
	if !strings.Contains(message, "payments[2]") {
		t.Fatal(message)
	}
	if !strings.Contains(message, "the others were committed") {
		t.Fatal(message)
	}
}

func TestServiceActualDryRunAndPartialOffsetCommitAreAudited(t *testing.T) {
	svc, user, store := brokerServiceFixtureStore(t)
	svc.options.Audit = brokersrepo.NewAudit(store)
	var stable, deny atomic.Bool
	stable.Store(true)
	deny.Store(true)
	var mu sync.Mutex
	committed := map[int32]int64{0: 3, 1: 4}
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := peer.metadata()
			md.Topics[0].Partitions = append(md.Topics[0].Partitions, kmsg.MetadataResponseTopicPartition{Partition: 1, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}})
			return md, nil
		case *kmsg.FindCoordinatorRequest:
			md := peer.metadata()
			out := kmsg.NewPtrFindCoordinatorResponse()
			out.NodeID = 1
			out.Host = md.Brokers[0].Host
			out.Port = md.Brokers[0].Port
			return out, nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			state := "Empty"
			if stable.Load() {
				state = "Stable"
			}
			out.Groups = []kmsg.DescribeGroupsResponseGroup{{Group: "group", State: state, ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			out := kmsg.NewPtrOffsetFetchResponse()
			topic := kmsg.OffsetFetchResponseTopic{Topic: "fixture"}
			mu.Lock()
			for _, partition := range []int32{0, 1} {
				topic.Partitions = append(topic.Partitions, kmsg.OffsetFetchResponseTopicPartition{Partition: partition, Offset: committed[partition]})
			}
			mu.Unlock()
			out.Topics = []kmsg.OffsetFetchResponseTopic{topic}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				item := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					offset := int64(10)
					if partition.Timestamp == -2 {
						offset = 2
					}
					item.Partitions = append(item.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: partition.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, item)
			}
			return out, nil
		case *kmsg.OffsetCommitRequest:
			if r.Group != "group" || r.Generation != -1 || r.MemberID != "" {
				return nil, fmt.Errorf("commit joined or impersonated member")
			}
			out := kmsg.NewPtrOffsetCommitResponse()
			mu.Lock()
			defer mu.Unlock()
			for _, topic := range r.Topics {
				item := kmsg.OffsetCommitResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					code := int16(0)
					if deny.Load() && partition.Partition == 1 {
						code = 29
					} else {
						committed[partition.Partition] = partition.Offset
					}
					item.Partitions = append(item.Partitions, kmsg.OffsetCommitResponseTopicPartition{Partition: partition.Partition, ErrorCode: code})
				}
				out.Topics = append(out.Topics, item)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})
	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()
	req := GroupResetReq{Mode: OffsetResetMode{Mode: "earliest"}}
	dry, err := svc.DryRunReset(ctx, cluster.ID, "group", req)
	if err != nil || dry.Warning == nil || dry.TotalLagBefore != 13 || dry.TotalLagAfter != 16 || len(dry.Partitions) != 2 {
		t.Fatal(dry, err)
	}
	if peer.count(8) != 0 {
		t.Fatal("dry run committed offsets")
	}
	if _, err = svc.ResetGroupOffsets(ctx, cluster.ID, "group", req, user); err == nil || !strings.Contains(err.Error(), "stop its consumers first") {
		t.Fatal(err)
	}
	if peer.count(8) != 0 {
		t.Fatal("active group reset was submitted")
	}
	stable.Store(false)
	if _, err = svc.ResetGroupOffsets(ctx, cluster.ID, "group", req, user); err == nil || !strings.Contains(err.Error(), "fixture[1]") || !strings.Contains(err.Error(), "others were committed") {
		t.Fatal(err)
	}
	mu.Lock()
	first, second := committed[0], committed[1]
	mu.Unlock()
	if first != 2 || second != 4 {
		t.Fatal("partial commit outcome changed", first, second)
	}
	var operation, rawDetail string
	if err = store.Reader.QueryRowContext(ctx, "SELECT operation,detail FROM broker_write_audit WHERE cluster_id=?", cluster.ID).Scan(&operation, &rawDetail); err != nil {
		t.Fatal(err)
	}
	var detail map[string]json.RawMessage
	if err = json.Unmarshal([]byte(rawDetail), &detail); err != nil {
		t.Fatal(err)
	}
	if operation != "reset_group_offsets" || string(detail["outcome"]) != `"failed"` || string(detail["partitions"]) != "2" || string(detail["error"]) == "null" || !strings.Contains(string(detail["partition_errors"]), `"partition":1`) {
		t.Fatal(operation, rawDetail)
	}
	deny.Store(false)
	updated, err := svc.ResetGroupOffsets(ctx, cluster.ID, "group", req, user)
	if err != nil || len(updated.Offsets) != 2 || updated.Offsets[0].CurrentOffset != 2 || updated.Offsets[1].CurrentOffset != 2 {
		t.Fatal(updated, err)
	}
	var audits int
	if err = store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM broker_write_audit WHERE cluster_id=?", cluster.ID).Scan(&audits); err != nil || audits != 2 {
		t.Fatal(audits, err)
	}
}
