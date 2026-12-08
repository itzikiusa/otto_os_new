package brokers

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

type epochFenceKafkaFixture struct {
	mu           sync.Mutex
	topics       map[string]struct{}
	allMetaHits  atomic.Int32
	partMetaHits atomic.Int32
	holdNextAll  atomic.Bool
	holdStarted  chan struct{}
	holdRelease  chan struct{}
	peer         *kafkaProtocolPeer
}

func newEpochFenceKafkaFixture(t *testing.T, initialTopics ...string) *epochFenceKafkaFixture {
	t.Helper()
	f := &epochFenceKafkaFixture{
		topics: map[string]struct{}{},
	}
	for _, name := range initialTopics {
		f.topics[name] = struct{}{}
	}
	f.peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			md := f.peer.metadata()
			md.Topics = nil
			f.mu.Lock()
			names := make([]string, 0, len(f.topics))
			for name := range f.topics {
				names = append(names, name)
			}
			f.mu.Unlock()
			sort.Strings(names)
			if r.Topics == nil {
				f.allMetaHits.Add(1)
				for _, name := range names {
					md.Topics = append(md.Topics, kmsg.MetadataResponseTopic{
						Topic:      kmsg.StringPtr(name),
						Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
					})
				}
				md.Topics = append(md.Topics, kmsg.MetadataResponseTopic{
					Topic:      kmsg.StringPtr("__consumer_offsets"),
					Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
				})
				if f.holdNextAll.CompareAndSwap(true, false) {
					f.mu.Lock()
					started := f.holdStarted
					release := f.holdRelease
					f.mu.Unlock()
					if started != nil {
						close(started)
					}
					if release != nil {
						<-release
					}
				}
			} else if len(r.Topics) > 0 {
				f.partMetaHits.Add(1)
				f.mu.Lock()
				for _, want := range r.Topics {
					if want.Topic == nil {
						continue
					}
					if _, ok := f.topics[*want.Topic]; ok {
						md.Topics = append(md.Topics, kmsg.MetadataResponseTopic{
							Topic:      kmsg.StringPtr(*want.Topic),
							Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0, Leader: 1, Replicas: []int32{1}, ISR: []int32{1}}},
						})
					}
				}
				f.mu.Unlock()
			}
			return md, nil
		case *kmsg.CreateTopicsRequest:
			out := kmsg.NewPtrCreateTopicsResponse()
			f.mu.Lock()
			for _, topic := range r.Topics {
				f.topics[topic.Topic] = struct{}{}
				out.Topics = append(out.Topics, kmsg.CreateTopicsResponseTopic{Topic: topic.Topic})
			}
			f.mu.Unlock()
			return out, nil
		case *kmsg.DeleteTopicsRequest:
			out := kmsg.NewPtrDeleteTopicsResponse()
			f.mu.Lock()
			for _, name := range r.TopicNames {
				delete(f.topics, name)
				out.Topics = append(out.Topics, kmsg.DeleteTopicsResponseTopic{Topic: kmsg.StringPtr(name)})
			}
			f.mu.Unlock()
			return out, nil
		case *kmsg.FindCoordinatorRequest:
			broker := f.peer.metadata().Brokers[0]
			resp := kmsg.NewPtrFindCoordinatorResponse()
			resp.NodeID = 1
			resp.Host = broker.Host
			resp.Port = broker.Port
			resp.Coordinators = []kmsg.FindCoordinatorResponseCoordinator{{Key: r.CoordinatorKey, NodeID: 1, Host: broker.Host, Port: broker.Port}}
			return resp, nil
		case *kmsg.ListGroupsRequest:
			return kmsg.NewPtrListGroupsResponse(), nil
		case *kmsg.DescribeGroupsRequest:
			resp := kmsg.NewPtrDescribeGroupsResponse()
			for _, g := range r.Groups {
				resp.Groups = append(resp.Groups, kmsg.DescribeGroupsResponseGroup{Group: g, State: "Stable", ProtocolType: "consumer"})
			}
			return resp, nil
		case *kmsg.OffsetFetchRequest:
			resp := kmsg.NewPtrOffsetFetchResponse()
			for _, topic := range r.Topics {
				resp.Topics = append(resp.Topics, kmsg.OffsetFetchResponseTopic{
					Topic:      topic.Topic,
					Partitions: []kmsg.OffsetFetchResponseTopicPartition{{Partition: 0, Offset: 4}},
				})
			}
			return resp, nil
		case *kmsg.ListOffsetsRequest:
			resp := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
				rt := kmsg.ListOffsetsResponseTopic{Topic: topic.Topic}
				for _, p := range topic.Partitions {
					off := int64(10)
					if p.Timestamp == -2 {
						off = 0
					}
					rt.Partitions = append(rt.Partitions, kmsg.ListOffsetsResponseTopicPartition{Partition: p.Partition, Offset: off})
				}
				resp.Topics = append(resp.Topics, rt)
			}
			return resp, nil
		default:
			return nil, fmt.Errorf("unexpected epoch-fence fixture API %d", req.Key())
		}
	})
	// Legacy v1 OffsetFetch exercises the explicit-partition metadata cache fallback path.
	f.peer.mu.Lock()
	f.peer.apiMax = map[int16]int16{9: 1}
	f.peer.mu.Unlock()
	return f
}

func (f *epochFenceKafkaFixture) armHold() (started <-chan struct{}, release func()) {
	st := make(chan struct{})
	rel := make(chan struct{})
	var once sync.Once
	f.mu.Lock()
	f.holdStarted = st
	f.holdRelease = rel
	f.mu.Unlock()
	f.holdNextAll.Store(true)
	return st, func() { once.Do(func() { close(rel) }) }
}

func TestDescribeGroupReusesWarmAllTopicsCacheAndInvalidatesOnMutationOrTTL(t *testing.T) {
	f := newEpochFenceKafkaFixture(t, "orders")
	c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: f.peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	ctx := context.Background()

	// 1. Cold DescribeGroup fetches all-topics metadata once (lag=6) and warms allTopicsAt.
	d1, err := c.DescribeGroup(ctx, "g1")
	if err != nil || d1.TotalLag != 6 {
		t.Fatalf("first DescribeGroup: %+v err=%v", d1, err)
	}
	if f.allMetaHits.Load() != 1 {
		t.Fatalf("expected 1 all-topics metadata RPC on cold DescribeGroup, got %d", f.allMetaHits.Load())
	}

	// 2. Second DescribeGroup within 1-min TTL reuses warm cache -> zero extra all-topics metadata RPCs.
	d2, err := c.DescribeGroup(ctx, "g2")
	if err != nil || d2.TotalLag != 6 {
		t.Fatalf("second DescribeGroup: %+v err=%v", d2, err)
	}
	if f.allMetaHits.Load() != 1 {
		t.Fatalf("expected warm DescribeGroup to avoid repeat all-topics metadata RPC, got %d", f.allMetaHits.Load())
	}

	// 3. Topic mutation invalidation bumps epoch + clears allTopicsAt -> next DescribeGroup refreshes.
	c.forgetPartitions("orders")
	if _, err := c.DescribeGroup(ctx, "g3"); err != nil {
		t.Fatalf("post-mutation DescribeGroup: %v", err)
	}
	if f.allMetaHits.Load() != 2 {
		t.Fatalf("expected mutation invalidation to trigger refresh (2), got %d", f.allMetaHits.Load())
	}

	// 4. 1-minute TTL expiration forces refresh on next DescribeGroup.
	c.mu.Lock()
	c.allTopicsAt = time.Now().Add(-2 * time.Minute)
	c.mu.Unlock()
	if _, err := c.DescribeGroup(ctx, "g4"); err != nil {
		t.Fatalf("post-TTL DescribeGroup: %v", err)
	}
	if f.allMetaHits.Load() != 3 {
		t.Fatalf("expected TTL expiry to trigger refresh (3), got %d", f.allMetaHits.Load())
	}
}

func TestMetadataEpochFencePreventsStalePublicationAcrossMutations(t *testing.T) {
	f := newEpochFenceKafkaFixture(t, "orders")
	c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: f.peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	ctx := context.Background()

	// Prime the admin client so controller discovery completes before holding metadata responses.
	if err := c.CreateTopic(ctx, CreateTopicReq{Name: "orders", Partitions: 1, ReplicationFactor: 1}); err != nil {
		t.Fatalf("prime admin CreateTopic: %v", err)
	}
	hitsBeforeCreate := f.allMetaHits.Load()

	// --- Scenario 1: In-flight Overview starts BEFORE CreateTopic("invoices"), completes AFTER ---
	started1, release1 := f.armHold()
	t.Cleanup(release1)
	overviewDone := make(chan error, 1)
	go func() {
		_, err := c.Overview(ctx)
		overviewDone <- err
	}()
	select {
	case <-started1:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for held Overview all-topics metadata request")
	}

	// Mutate live cluster topics while Overview metadata response is held in flight.
	if err := c.CreateTopic(ctx, CreateTopicReq{Name: "invoices", Partitions: 1, ReplicationFactor: 1}); err != nil {
		t.Fatalf("CreateTopic during held Overview: %v", err)
	}
	// Release the stale pre-CreateTopic metadata response (contains only "orders").
	release1()
	if err := <-overviewDone; err != nil {
		t.Fatalf("held Overview failed: %v", err)
	}

	// Stale pre-mutation response MUST NOT publish allTopicsAt or stale partition cache.
	c.mu.Lock()
	warmAfterStaleCreate := !c.allTopicsAt.IsZero()
	c.mu.Unlock()
	if warmAfterStaleCreate {
		t.Fatal("stale in-flight Overview published allTopicsAt after CreateTopic mutation")
	}

	// Normal route fallback: DescribeGroup must fetch fresh all-topics metadata and observe BOTH orders + invoices (lag=12).
	dPostCreate, err := c.DescribeGroup(ctx, "g-post-create")
	if err != nil {
		t.Fatalf("post-CreateTopic DescribeGroup: %v", err)
	}
	if dPostCreate.TotalLag != 12 {
		t.Fatalf("expected post-CreateTopic DescribeGroup lag=12 across orders+invoices, got %d (stale cache hid new topic)", dPostCreate.TotalLag)
	}
	if got := f.allMetaHits.Load(); got != hitsBeforeCreate+2 {
		t.Fatalf("expected exactly 2 all-topics metadata RPCs (1 held stale + 1 fresh fallback), got %d (baseline %d)", got, hitsBeforeCreate)
	}

	// Newly warmed post-mutation epoch is now reusable with zero extra metadata RPCs.
	dWarmCreate, err := c.DescribeGroup(ctx, "g-warm-after-create")
	if err != nil || dWarmCreate.TotalLag != 12 {
		t.Fatalf("warm post-CreateTopic DescribeGroup: %+v err=%v", dWarmCreate, err)
	}
	if got := f.allMetaHits.Load(); got != hitsBeforeCreate+2 {
		t.Fatalf("expected warm cache hit after fresh fallback, got %d hits", got)
	}

	// --- Scenario 2: In-flight DescribeGroup starts BEFORE DeleteTopic("invoices"), completes AFTER ---
	c.forgetPartitions("orders") // force next DescribeGroup onto cold all-topics fetch
	started2, release2 := f.armHold()
	t.Cleanup(release2)
	descDone := make(chan error, 1)
	go func() {
		_, err := c.DescribeGroup(ctx, "g-during-delete")
		descDone <- err
	}()
	select {
	case <-started2:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for held DescribeGroup all-topics metadata request")
	}

	if err := c.DeleteTopic(ctx, "invoices"); err != nil {
		t.Fatalf("DeleteTopic during held DescribeGroup: %v", err)
	}
	release2()
	if err := <-descDone; err != nil {
		t.Fatalf("held DescribeGroup failed: %v", err)
	}

	c.mu.Lock()
	warmAfterStaleDelete := !c.allTopicsAt.IsZero()
	_, resurrected := c.partitions["invoices"]
	c.mu.Unlock()
	if warmAfterStaleDelete || resurrected {
		t.Fatalf("stale in-flight DescribeGroup resurrected deleted topic or allTopicsAt: warm=%v resurrected=%v", warmAfterStaleDelete, resurrected)
	}

	// Normal route fallback after DeleteTopic sees ONLY "orders" (lag=6).
	dPostDelete, err := c.DescribeGroup(ctx, "g-post-delete")
	if err != nil {
		t.Fatalf("post-DeleteTopic DescribeGroup: %v", err)
	}
	if dPostDelete.TotalLag != 6 {
		t.Fatalf("expected post-DeleteTopic DescribeGroup lag=6 (only orders), got %d", dPostDelete.TotalLag)
	}
}

func TestPartialTopicMetadataNeverWarmsAllTopicsAndCloseFencesPublication(t *testing.T) {
	f := newEpochFenceKafkaFixture(t, "orders", "invoices")
	c, err := ConnectKafka(KafkaConnSpec{BootstrapServers: f.peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. Connector-85 partial-metadata witness: single-topic fetch populates only c.partitions["orders"],
	// never setting allTopicsAt.
	parts, _, err := c.TopicPartitions(ctx, "orders")
	if err != nil || len(parts) != 1 {
		t.Fatalf("partial TopicPartitions(orders): parts=%+v err=%v", parts, err)
	}
	if f.partMetaHits.Load() != 1 || f.allMetaHits.Load() != 0 {
		t.Fatalf("expected 1 partial metadata hit and 0 all-topics hits, got partial=%d all=%d", f.partMetaHits.Load(), f.allMetaHits.Load())
	}
	c.mu.Lock()
	partialHasOrders := len(c.partitions["orders"].ids) == 1
	warmAfterPartial := !c.allTopicsAt.IsZero()
	epochBeforeClose := c.metadataEpoch
	c.mu.Unlock()
	if !partialHasOrders || warmAfterPartial {
		t.Fatalf("partial metadata invariant violated: hasOrders=%v warmAll=%v", partialHasOrders, warmAfterPartial)
	}

	// 2. Subsequent DescribeGroup must NOT reuse partial snapshot; it must fetch full cluster metadata
	// and compute lag across BOTH orders and invoices (lag=12).
	detail, err := c.DescribeGroup(ctx, "g-after-partial")
	if err != nil || detail.TotalLag != 12 {
		t.Fatalf("DescribeGroup after partial fetch: detail=%+v err=%v (want lag=12)", detail, err)
	}
	if f.allMetaHits.Load() != 1 {
		t.Fatalf("expected DescribeGroup after partial fetch to issue 1 full all-topics metadata RPC, got %d", f.allMetaHits.Load())
	}

	// 3. Profile rotation / Close fence: Close() bumps metadataEpoch and clears cache; late publication
	// from any prior epoch is rejected.
	c.Close()
	c.mu.Lock()
	epochAfterClose := c.metadataEpoch
	clearedAtClose := c.allTopicsAt.IsZero() && len(c.partitions) == 0
	c.mu.Unlock()
	if epochAfterClose <= epochBeforeClose || !clearedAtClose {
		t.Fatalf("Close did not bump epoch or clear cache: before=%d after=%d cleared=%v", epochBeforeClose, epochAfterClose, clearedAtClose)
	}
	late := &kmsg.MetadataResponse{
		Topics: []kmsg.MetadataResponseTopic{{
			Topic:      kmsg.StringPtr("orders"),
			Partitions: []kmsg.MetadataResponseTopicPartition{{Partition: 0}},
		}},
	}
	if c.rememberAllPartitions(epochBeforeClose, late) {
		t.Fatal("rememberAllPartitions succeeded after Close")
	}
	c.rememberPartitions(epochBeforeClose, late)
	c.mu.Lock()
	stillClean := c.allTopicsAt.IsZero() && len(c.partitions) == 0
	c.mu.Unlock()
	if !stillClean {
		t.Fatal("late post-Close publication mutated cache")
	}
}
