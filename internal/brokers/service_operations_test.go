package brokers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/core"
)

func TestServiceActualPacketStatsNegativePoliciesAndGroupVerdictCaches(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var denied atomic.Bool
	denied.Store(true)
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch request := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range request.Topics {
				item := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, partition := range topic.Partitions {
					offset := int64(8)
					if partition.Timestamp == -2 {
						offset = 2
					}
					item.Partitions = append(item.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: partition.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, item)
			}
			return out, nil
		case *kmsg.DescribeConfigsRequest:
			out := kmsg.NewPtrDescribeConfigsResponse()
			for _, resource := range request.Resources {
				out.Resources = append(out.Resources, kmsg.DescribeConfigsResponseResource{ResourceType: resource.ResourceType, ResourceName: resource.ResourceName, ErrorCode: 29})
			}
			return out, nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			if denied.Load() {
				out.ErrorCode = 30
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})
	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()
	if topics, err := svc.ListTopics(ctx, cluster.ID); err != nil || len(topics) != 1 || topics[0].MessageCount != -1 {
		t.Fatal(topics, err)
	}
	stats, err := svc.BatchTopicStats(ctx, cluster.ID, []string{"fixture"})
	if err != nil || stats["fixture"].MessageCount != 6 || stats["fixture"].CleanupPolicy != nil {
		t.Fatal(stats, err)
	}
	before := peer.count(32)
	if before != 1 {
		t.Fatal(before)
	}
	if _, err = svc.BatchTopicStats(ctx, cluster.ID, []string{"fixture"}); err != nil {
		t.Fatal(err)
	}
	if peer.count(32) != before {
		t.Fatal("negative cleanup policy was retried")
	}
	if _, err = svc.ListGroups(ctx, cluster.ID); err == nil {
		t.Fatal("ACL denial accepted")
	}
	groupsBefore := peer.count(16)
	if _, err = svc.ListGroups(ctx, cluster.ID); err == nil {
		t.Fatal("cached ACL denial accepted")
	}
	if peer.count(16) != groupsBefore {
		t.Fatal("group denial was re-probed")
	}
	denied.Store(false)
	if _, err = svc.UpdateCluster(ctx, cluster.ID, UpsertClusterReq{Name: "changed", BootstrapServers: peer.Address()}); err != nil {
		t.Fatal(err)
	}
	if groups, err := svc.ListGroups(ctx, cluster.ID); err != nil || len(groups) != 0 {
		t.Fatal(groups, err)
	}
	if peer.count(16) <= groupsBefore {
		t.Fatal("edit did not clear group verdict")
	}
	if _, err = svc.BatchTopicStats(ctx, cluster.ID, []string{"fixture"}); err != nil {
		t.Fatal(err)
	}
	if peer.count(32) != before+1 {
		t.Fatal("edit did not clear negative cleanup policy")
	}
}

func TestServiceCloseJoinsActualRequestAndRejectsLaterReads(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var once sync.Once
	peer := newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		if _, ok := req.(*kmsg.MetadataRequest); ok {
			once.Do(func() { close(entered) })
			<-release
			return kmsg.NewPtrMetadataResponse(), nil
		}
		return nil, fmt.Errorf("unexpected API")
	})
	cluster := serviceCluster(t, svc, user, peer.Address())
	result := make(chan error, 1)
	go func() { _, err := svc.ListTopics(context.Background(), cluster.ID); result <- err }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	closed := make(chan struct{})
	go func() { svc.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not join request")
	}
	if err := <-result; err == nil {
		t.Fatal("cancelled request succeeded")
	}
	if _, err := svc.GetRow(context.Background(), cluster.ID); err == nil {
		t.Fatal("read accepted after shutdown")
	}
	if _, err := svc.ListClusters(context.Background(), "fixture"); err == nil {
		t.Fatal("list accepted after shutdown")
	}
}

func TestServiceConnectionTestIsTransientAndFailedProbeIsResult(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	cluster := serviceCluster(t, svc, user, "127.0.0.1:1")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	result, err := svc.Test(ctx, cluster.ID)
	if err != nil || result.Ok || result.BrokerCount != 0 || result.LatencyMS != 0 || result.Message == "" {
		t.Fatal(result, err)
	}
	svc.mu.Lock()
	count := len(svc.pool)
	svc.mu.Unlock()
	if count != 0 {
		t.Fatal("failed transient test poisoned pool")
	}
	_, err = svc.Test(context.Background(), "missing")
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.NotFound {
		t.Fatal(err)
	}
}
