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
)

func TestSourceServiceMetricsSweepIsSingleFlight(t *testing.T) {
	svc, _ := brokerServiceFixture(t)
	gate, state := svc.sweepLock("fixture"), svc.sampler("fixture")
	var runs atomic.Int32
	sweep := func(context.Context) (int64, error) { runs.Add(1); time.Sleep(200 * time.Millisecond); return 42, nil }
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := svc.sweepIfDue(context.Background(), gate, state, nil, sweep); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := svc.sweepIfDue(context.Background(), gate, state, nil, sweep); err != nil {
		t.Fatal(err)
	}
	if runs.Load() != 1 {
		t.Fatal(runs.Load())
	}
	state.mu.Lock()
	total := state.state.CachedTotal()
	state.mu.Unlock()
	if total == nil || *total != 42 {
		t.Fatal(total)
	}
}

func TestServiceCancelledMetricsCallerLeavesOwnedSweepToFinishAndJoin(t *testing.T) {
	svc, _ := brokerServiceFixture(t)
	gate, state := svc.sweepLock("fixture"), svc.sampler("fixture")
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- svc.sweepIfDue(ctx, gate, state, nil, func(context.Context) (int64, error) { close(entered); <-release; return 42, nil })
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("sweep did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("dropped caller retained waiter")
	}
	closed := make(chan struct{})
	go func() { svc.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("shutdown failed to join owned blocking sweep")
	case <-time.After(50 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("completed sweep not joined")
	}
	state.mu.Lock()
	total := state.state.CachedTotal()
	state.mu.Unlock()
	if total == nil || *total != 42 {
		t.Fatal("dropped HTTP request lost sweep result", total)
	}
}

func TestServiceMetricsActualWatermarksColdShareAndWarmTTL(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	var peer *kafkaProtocolPeer
	peer = newKafkaProtocolPeer(t, func(req kmsg.Request) (kmsg.Response, error) {
		switch r := req.(type) {
		case *kmsg.MetadataRequest:
			return peer.metadata(), nil
		case *kmsg.ListOffsetsRequest:
			time.Sleep(20 * time.Millisecond)
			out := kmsg.NewPtrListOffsetsResponse()
			for _, topic := range r.Topics {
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
		}
		return nil, fmt.Errorf("unexpected API %d", req.Key())
	})
	cluster := serviceCluster(t, svc, user, peer.Address())
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			metrics, err := svc.Metrics(context.Background(), cluster.ID)
			if err != nil || metrics.TotalMessages != 6 || metrics.PrometheusAvailable {
				t.Error(metrics, err)
			}
		}()
	}
	wg.Wait()
	if peer.count(2) != 2 {
		t.Fatal("cold polls duplicated cluster watermark sweep", peer.count(2))
	}
	metrics, err := svc.Metrics(context.Background(), cluster.ID)
	if err != nil || metrics.TotalMessages != 6 || peer.count(2) != 2 || len(metrics.Throughput) != 1 {
		t.Fatal(metrics, err, peer.count(2))
	}
}
