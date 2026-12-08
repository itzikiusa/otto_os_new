package brokers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/core"
)

func peerTotalRequests(p *kafkaProtocolPeer) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

func waitForGroupSweepIdle(t *testing.T, svc *Service, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.Lock()
		cat := svc.groupCatalogs[id]
		running := cat != nil && cat.sweep != nil
		svc.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("group lag sweep for cluster %s did not finish in time", id)
}

func findCoordinatorResp(peer *kafkaProtocolPeer) *kmsg.FindCoordinatorResponse {
	md := peer.metadata()
	out := kmsg.NewPtrFindCoordinatorResponse()
	out.NodeID = 1
	out.Host = md.Brokers[0].Host
	out.Port = md.Brokers[0].Port
	return out
}

func TestGroupCatalogMonotonicGenerationAndLagCacheReuse(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{
				{Group: "orders-cg", ProtocolType: "consumer"},
				{Group: "connect-sink", ProtocolType: "connect"},
			}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return findCoordinatorResp(peer), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				proto := "consumer"
				if g == "connect-sink" {
					proto = "connect"
				}
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{
					Group:        g,
					State:        "Stable",
					ProtocolType: proto,
					Members:      []kmsg.DescribeGroupsResponseGroupMember{{MemberID: "m1"}},
				})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			if r.Group == "connect-sink" {
				return nil, fmt.Errorf("non-consumer group should not query offsets")
			}
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "fixture",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 3}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(10)
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()

	cat1, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cat1.Generation != 1 || cat1.LagPending || len(cat1.Groups) != 2 {
		t.Fatalf("unexpected first catalog: %+v", cat1)
	}
	if cat1.Groups[0].GroupID != "connect-sink" || cat1.Groups[0].TotalLag != nil || cat1.Groups[0].LagPending {
		t.Fatalf("unexpected connect-sink row: %+v", cat1.Groups[0])
	}
	if cat1.Groups[1].GroupID != "orders-cg" || cat1.Groups[1].TotalLag == nil || *cat1.Groups[1].TotalLag != 7 || cat1.Groups[1].LagPending {
		t.Fatalf("unexpected orders-cg row: %+v", cat1.Groups[1])
	}
	raw, err := json.Marshal(cat1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"group_id":"connect-sink","state":"Stable","protocol_type":"connect","members":1,"total_lag":null,"lag_pending":false`) {
		t.Fatalf("missing explicit null total_lag in JSON: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"group_id":"orders-cg","state":"Stable","protocol_type":"consumer","members":1,"total_lag":7,"lag_pending":false`) {
		t.Fatalf("unexpected orders-cg JSON: %s", string(raw))
	}

	offsetFetchAfterFirst := peer.count(9)
	if offsetFetchAfterFirst != 1 {
		t.Fatalf("expected 1 OffsetFetch after first catalog, got %d", offsetFetchAfterFirst)
	}

	// Next catalog publication increments generation monotonically and reuses the 30s lag cache.
	cat2, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cat2.Generation != 2 || cat2.LagPending {
		t.Fatalf("expected generation=2 (monotonic) and lag_pending=false, got %+v", cat2)
	}
	if cat2.Groups[1].TotalLag == nil || *cat2.Groups[1].TotalLag != 7 {
		t.Fatalf("cached lag lost on second catalog: %+v", cat2.Groups[1])
	}
	if peer.count(9) != offsetFetchAfterFirst {
		t.Fatalf("30s lag cache was bypassed: OffsetFetch count %d -> %d", offsetFetchAfterFirst, peer.count(9))
	}

	// Polling with the superseded generation triggers resync with 0 discovery RPCs.
	listBefore := peer.count(16)
	oldGen := cat1.Generation
	resyncResp, err := svc.ListGroupsDeltas(ctx, cluster.ID, &oldGen, cat1.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if !resyncResp.Resync || resyncResp.Generation != cat2.Generation || resyncResp.Deltas == nil || len(resyncResp.Deltas) != 0 {
		t.Fatalf("expected resync on superseded generation, got %+v", resyncResp)
	}
	if peer.count(16) != listBefore {
		t.Fatalf("delta poll triggered discovery: %d -> %d", listBefore, peer.count(16))
	}
}

func TestGroupCatalogHeldLagPublishesSingleDeltaThenEmptyWithZeroDiscovery(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	svc.groupLagWaitTime = 40 * time.Millisecond

	enteredLag := make(chan struct{})
	releaseLag := make(chan struct{})
	var enterOnce, releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseLag) })

	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "orders-cg", ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return findCoordinatorResp(peer), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{
					Group:        g,
					State:        "Stable",
					ProtocolType: "consumer",
					Members:      []kmsg.DescribeGroupsResponseGroupMember{{MemberID: "m1"}},
				})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			enterOnce.Do(func() { close(enteredLag) })
			<-releaseLag
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "fixture",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 4}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(15)
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()

	cat, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-enteredLag:
	case <-time.After(2 * time.Second):
		t.Fatal("lag sweep did not enter OffsetFetch")
	}
	if cat.Generation != 1 || !cat.LagPending || len(cat.Groups) != 1 {
		t.Fatalf("expected pending catalog, got %+v", cat)
	}
	if cat.Groups[0].TotalLag != nil || !cat.Groups[0].LagPending {
		t.Fatalf("held row must be total_lag=nil, lag_pending=true, got %+v", cat.Groups[0])
	}

	// Polling while held reports pending with empty deltas and 0 discovery RPCs.
	listBefore := peer.count(16)
	gen := cat.Generation
	mid, err := svc.ListGroupsDeltas(ctx, cluster.ID, &gen, cat.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if mid.Resync || !mid.LagPending || len(mid.Deltas) != 0 || peer.count(16) != listBefore {
		t.Fatalf("unexpected in-flight delta response: %+v (listCalls=%d)", mid, peer.count(16))
	}

	// Release held lag operation and wait for sweep completion.
	releaseOnce.Do(func() { close(releaseLag) })
	waitForGroupSweepIdle(t, svc, cluster.ID)

	totalBefore := peerTotalRequests(peer)
	listBefore = peer.count(16)

	// Poll from the catalog's older cursor -> exactly one delta at a higher seq.
	d1, err := svc.ListGroupsDeltas(ctx, cluster.ID, &gen, cat.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if d1.Resync || d1.LagPending || d1.Generation != cat.Generation || d1.Seq <= cat.Seq {
		t.Fatalf("unexpected completed delta header: %+v (cat.Seq=%d)", d1, cat.Seq)
	}
	if len(d1.Deltas) != 1 || d1.Deltas[0].GroupID != "orders-cg" || d1.Deltas[0].TotalLag == nil || *d1.Deltas[0].TotalLag != 11 || d1.Deltas[0].LagPending {
		t.Fatalf("expected single delta with total_lag=11, got %+v", d1.Deltas)
	}
	if peer.count(16) != listBefore || peerTotalRequests(peer) != totalBefore {
		t.Fatalf("delta poll touched peer: list=%d->%d total=%d->%d", listBefore, peer.count(16), totalBefore, peerTotalRequests(peer))
	}

	// Repeated polling after that cursor returns empty deltas with 0 discovery RPCs.
	d2, err := svc.ListGroupsDeltas(ctx, cluster.ID, &gen, d1.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if d2.Resync || d2.LagPending || d2.Seq != d1.Seq || d2.Deltas == nil || len(d2.Deltas) != 0 {
		t.Fatalf("expected empty steady-state delta, got %+v", d2)
	}
	if peer.count(16) != listBefore || peerTotalRequests(peer) != totalBefore {
		t.Fatalf("repeated delta poll touched peer: list=%d->%d total=%d->%d", listBefore, peer.count(16), totalBefore, peerTotalRequests(peer))
	}
}

func TestGroupCatalogEvictionCancelsSweepReturnsResyncAndRejectsStaleCommit(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	svc.groupLagWaitTime = 40 * time.Millisecond

	enteredA := make(chan struct{})
	releaseA := make(chan struct{})
	var enterAOnce, releaseAOnce sync.Once
	defer releaseAOnce.Do(func() { close(releaseA) })

	var peerA *kafkaProtocolPeer
	peerA = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peerA.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "orders-cg", ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return findCoordinatorResp(peerA), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			enterAOnce.Do(func() { close(enteredA) })
			<-releaseA
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "fixture",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 10}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(50) // lag = 40
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected peerA API %d", req.Key())
	})

	var peerB *kafkaProtocolPeer
	peerB = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peerB.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "orders-cg", ProtocolType: "consumer"}}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return findCoordinatorResp(peerB), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "fixture",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 10}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(19) // lag = 9
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected peerB API %d", req.Key())
	})

	cluster := serviceCluster(t, svc, user, peerA.Address())
	ctx := context.Background()

	catA, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-enteredA:
	case <-time.After(2 * time.Second):
		t.Fatal("peerA lag sweep did not enter OffsetFetch")
	}
	if !catA.LagPending || catA.Groups[0].TotalLag != nil {
		t.Fatalf("expected pending peerA catalog, got %+v", catA)
	}

	svc.mu.Lock()
	catStateA := svc.groupCatalogs[cluster.ID]
	if catStateA == nil || catStateA.sweep == nil {
		svc.mu.Unlock()
		t.Fatal("expected active sweep for peerA")
	}
	ownerA := catStateA.owner
	sweepDoneA := catStateA.sweep.done
	svc.mu.Unlock()

	// Updating the cluster profile evicts peerA and cancels its lag sweep immediately.
	if _, err = svc.UpdateCluster(ctx, cluster.ID, UpsertClusterReq{
		Name:             "replaced",
		BootstrapServers: peerB.Address(),
		SecurityProtocol: Plaintext,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sweepDoneA:
	case <-time.After(2 * time.Second):
		t.Fatal("evicted peerA lag sweep was not cancelled promptly")
	}

	// Old-generation poll after eviction returns resync:true without discovery.
	genA := catA.Generation
	resyncA, err := svc.ListGroupsDeltas(ctx, cluster.ID, &genA, catA.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if !resyncA.Resync || resyncA.Deltas == nil || len(resyncA.Deltas) != 0 {
		t.Fatalf("expected resync after eviction, got %+v", resyncA)
	}

	// Replacement profile B publishes a new catalog generation with lag 9.
	catB, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if catB.Generation <= catA.Generation || catB.LagPending || catB.Groups[0].TotalLag == nil || *catB.Groups[0].TotalLag != 9 {
		t.Fatalf("unexpected replacement catalog: %+v", catB)
	}

	// Late stale result from retired ownerA must be rejected and never pollute replacement B.
	staleLag := int64(40)
	if svc.recordGroupLag(cluster.ID, ownerA, "orders-cg", &staleLag) {
		t.Fatal("late stale lag commit from retired owner was accepted")
	}
	releaseAOnce.Do(func() { close(releaseA) })

	genB := catB.Generation
	deltaB, err := svc.ListGroupsDeltas(ctx, cluster.ID, &genB, catB.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if deltaB.Resync || deltaB.LagPending || len(deltaB.Deltas) != 0 {
		t.Fatalf("stale result leaked into replacement snapshot: %+v", deltaB)
	}
	svc.mu.Lock()
	entryB := svc.groupCatalogs[cluster.ID].entries["orders-cg"]
	svc.mu.Unlock()
	if entryB.totalLag == nil || *entryB.totalLag != 9 {
		t.Fatalf("replacement lag overwritten by stale owner: %+v", entryB)
	}

	// Deleting the cluster also evicts the catalog and triggers resync.
	if err = svc.DeleteCluster(ctx, cluster.ID); err != nil {
		t.Fatal(err)
	}
	afterDelete, err := svc.ListGroupsDeltas(ctx, cluster.ID, &genB, catB.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if !afterDelete.Resync || len(afterDelete.Deltas) != 0 {
		t.Fatalf("expected resync after delete, got %+v", afterDelete)
	}
}

func TestGroupCatalogUnknownEmptyOffsetAndForbiddenLagStayNull(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			out.Groups = []kmsg.ListGroupsResponseGroup{
				{Group: "acl-cg", ProtocolType: "consumer"},
				{Group: "caught-up", ProtocolType: "consumer"},
				{Group: "connect-cg", ProtocolType: "connect"},
				{Group: "empty-cg", ProtocolType: "consumer"},
				{Group: "simple-cg", ProtocolType: ""},
			}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return findCoordinatorResp(peer), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				proto := "consumer"
				if g == "connect-cg" {
					proto = "connect"
				} else if g == "simple-cg" {
					proto = ""
				}
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: proto})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			out := kmsg.NewPtrOffsetFetchResponse()
			switch r.Group {
			case "acl-cg":
				out.ErrorCode = 30
			case "empty-cg":
				// No committed offsets -> unknown (null), never 0.
			case "caught-up":
				out.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic:      "fixture",
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 10}},
				}}
			case "simple-cg":
				out.Topics = []kmsg.OffsetFetchResponseTopic{{
					Topic:      "fixture",
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 5}},
				}}
			default:
				return nil, fmt.Errorf("unexpected OffsetFetch for group %s", r.Group)
			}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(10)
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()

	cat, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cat.LagPending || len(cat.Groups) != 5 {
		t.Fatalf("unexpected catalog: %+v", cat)
	}
	byID := make(map[string]GroupCatalogEntry, len(cat.Groups))
	for _, g := range cat.Groups {
		byID[g.GroupID] = g
	}
	if byID["acl-cg"].TotalLag != nil || byID["acl-cg"].LagPending {
		t.Fatalf("acl-cg must be null/not-pending: %+v", byID["acl-cg"])
	}
	if byID["empty-cg"].TotalLag != nil || byID["empty-cg"].LagPending {
		t.Fatalf("empty-cg must be null/not-pending (not 0): %+v", byID["empty-cg"])
	}
	if byID["connect-cg"].TotalLag != nil || byID["connect-cg"].LagPending {
		t.Fatalf("connect-cg must be null/not-pending: %+v", byID["connect-cg"])
	}
	if byID["caught-up"].TotalLag == nil || *byID["caught-up"].TotalLag != 0 || byID["caught-up"].LagPending {
		t.Fatalf("caught-up must be 0/not-pending: %+v", byID["caught-up"])
	}
	if byID["simple-cg"].TotalLag == nil || *byID["simple-cg"].TotalLag != 5 || byID["simple-cg"].LagPending {
		t.Fatalf("simple-cg must be 5/not-pending: %+v", byID["simple-cg"])
	}

	// Per-group ACL error must not poison cluster-wide groupDenied for delta polls.
	gen := cat.Generation
	deltas, err := svc.ListGroupsDeltas(ctx, cluster.ID, &gen, 0)
	if err != nil {
		t.Fatalf("delta poll failed after per-group ACL error: %v", err)
	}
	if deltas.Resync || deltas.LagPending || len(deltas.Deltas) != 4 {
		t.Fatalf("expected 4 eligible group deltas from since=0, got %+v", deltas)
	}
}

func TestGroupCatalogBoundedFourWorkersAndExpiryResync(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var inFlight, peak atomic.Int32
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListGroupsRequest:
			out := kmsg.NewPtrListGroupsResponse()
			for i := 0; i < 12; i++ {
				out.Groups = append(out.Groups, kmsg.ListGroupsResponseGroup{
					Group:        fmt.Sprintf("g-%02d", i),
					ProtocolType: "consumer",
				})
			}
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			return findCoordinatorResp(peer), nil
		case *kmsg.DescribeGroupsRequest:
			out := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
			}
			return out, nil
		case *kmsg.OffsetFetchRequest:
			cur := inFlight.Add(1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			inFlight.Add(-1)
			out := kmsg.NewPtrOffsetFetchResponse()
			out.Topics = []kmsg.OffsetFetchResponseTopic{{
				Topic:      "fixture",
				Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 7}},
			}}
			return out, nil
		case *kmsg.ListOffsetsRequest:
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				row := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					offset := int64(10)
					if p.Timestamp == -2 {
						offset = 0
					}
					row.Partitions = append(row.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: offset})
				}
				out.Topics = append(out.Topics, row)
			}
			return out, nil
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})

	cluster := serviceCluster(t, svc, user, peer.Address())
	ctx := context.Background()

	cat, err := svc.ListGroupsCatalog(ctx, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cat.LagPending {
		waitForGroupSweepIdle(t, svc, cluster.ID)
		cat, err = svc.ListGroupsCatalog(ctx, cluster.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range cat.Groups {
		if g.TotalLag == nil || *g.TotalLag != 3 {
			t.Fatalf("expected lag 3 for %s, got %+v", g.GroupID, g)
		}
	}
	if p := peak.Load(); p < 1 || p > groupLagWorkers {
		t.Fatalf("worker concurrency out of bounds [1..%d]: peak=%d", groupLagWorkers, p)
	}

	// Expire the catalog (>90s) and verify delta poll detaches and returns resync:true.
	svc.mu.Lock()
	svc.groupCatalogs[cluster.ID].fetchedAt = time.Now().Add(-groupCatalogTTL - time.Second)
	svc.mu.Unlock()

	gen := cat.Generation
	expired, err := svc.ListGroupsDeltas(ctx, cluster.ID, &gen, cat.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if !expired.Resync || expired.Deltas == nil || len(expired.Deltas) != 0 {
		t.Fatalf("expected resync on expired catalog, got %+v", expired)
	}
	svc.mu.Lock()
	_, stillPresent := svc.groupCatalogs[cluster.ID]
	svc.mu.Unlock()
	if stillPresent {
		t.Fatal("expired catalog was not detached")
	}
}

func TestGroupCatalogClusterACLDenialAndShutdownJoin(t *testing.T) {
	t.Run("cluster_acl_denial_caches_for_catalog_and_deltas", func(t *testing.T) {
		svc, user := brokerServiceFixture(t)
		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			if req.Key() == 3 {
				return peer.metadata(), nil
			}
			if req.Key() == 16 {
				r := kmsg.NewPtrListGroupsResponse()
				r.ErrorCode = 30
				return r, nil
			}
			return nil, fmt.Errorf("unexpected API %d", req.Key())
		})
		cluster := serviceCluster(t, svc, user, peer.Address())
		ctx := context.Background()

		_, err := svc.ListGroupsCatalog(ctx, cluster.ID)
		var ce core.Error
		if !errors.As(err, &ce) || ce.Kind != core.Forbidden {
			t.Fatalf("expected Forbidden on ListGroups ACL 30, got %v", err)
		}
		before := peer.count(16)
		if _, err = svc.ListGroupsCatalog(ctx, cluster.ID); !errors.As(err, &ce) || ce.Kind != core.Forbidden {
			t.Fatalf("expected cached Forbidden on catalog, got %v", err)
		}
		if _, err = svc.ListGroupsDeltas(ctx, cluster.ID, nil, 0); !errors.As(err, &ce) || ce.Kind != core.Forbidden {
			t.Fatalf("expected cached Forbidden on deltas, got %v", err)
		}
		if peer.count(16) != before {
			t.Fatalf("cached ACL denial re-probed broker: %d -> %d", before, peer.count(16))
		}
	})

	t.Run("shutdown_cancels_and_joins_active_lag_sweep", func(t *testing.T) {
		svc, user := brokerServiceFixture(t)
		svc.groupLagWaitTime = 30 * time.Millisecond
		entered := make(chan struct{})
		release := make(chan struct{})
		var enterOnce, releaseOnce sync.Once
		defer releaseOnce.Do(func() { close(release) })

		var peer *kafkaProtocolPeer
		peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
			switch r := req.(type) {
			case *kmsg.MetadataRequest:
				return peer.metadata(), nil
			case *kmsg.ListGroupsRequest:
				out := kmsg.NewPtrListGroupsResponse()
				out.Groups = []kmsg.ListGroupsResponseGroup{{Group: "slow-cg", ProtocolType: "consumer"}}
				return out, nil
			case *kmsg.FindCoordinatorRequest:
				return findCoordinatorResp(peer), nil
			case *kmsg.DescribeGroupsRequest:
				out := kmsg.NewPtrDescribeGroupsResponse()
				for _, g := range r.Groups {
					out.Groups = append(out.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
				}
				return out, nil
			case *kmsg.OffsetFetchRequest:
				enterOnce.Do(func() { close(entered) })
				<-release
				return kmsg.NewPtrOffsetFetchResponse(), nil
			}
			return nil, fmt.Errorf("unexpected API %d", req.Key())
		})
		cluster := serviceCluster(t, svc, user, peer.Address())
		if _, err := svc.ListGroupsCatalog(context.Background(), cluster.ID); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("sweep did not start")
		}
		closed := make(chan struct{})
		go func() {
			svc.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(3 * time.Second):
			t.Fatal("Service.Close did not cancel and join active group lag sweep")
		}
	})
}
