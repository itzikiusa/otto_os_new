package native

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestKafkaExactOffsetOrderCompactionAndNullableBytes(t *testing.T) {
	batch := kafkaFixtureBatch(0, 4, []kmsg.Record{
		{OffsetDelta: 1, Value: nil},
		{OffsetDelta: 3, Key: []byte{}, Value: []byte{}},
	})
	peer := kafkaConsumePeer(t, batch, 5)
	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	targets := []PartitionStart{
		{Partition: 0, Offset: 3}, {Partition: 0, Offset: 1},
		{Partition: 0, Offset: 3}, {Partition: 0, Offset: 2},
		{Partition: 0, Offset: 0}, {Partition: 0, Offset: 55},
	}
	result, err := client.ConsumeExact(context.Background(), "fixture", targets)
	if err != nil || result.Truncated || result.Incomplete || result.ScanCapped || result.NextOffsets != nil {
		t.Fatal(result, err)
	}
	if result.Scanned != 2 || len(result.Messages) != 2 || len(result.Partitions) != 1 ||
		result.Partitions[0] != (PartitionRange{Partition: 0, Low: 0, High: 5}) {
		t.Fatal(result)
	}
	first, second := result.Messages[0], result.Messages[1]
	if first.Offset != 3 || first.Key == nil || first.Value == nil ||
		second.Offset != 1 || second.Key != nil || second.Value != nil {
		t.Fatal(first, second)
	}
	if peer.count(1) != 1 || peer.count(8) != 0 || peer.count(11) != 0 {
		t.Fatal("exact read should use one Fetch without joining or committing")
	}
}

func TestKafkaExactOffsetCancellationStopsAnInFlightFetch(t *testing.T) {
	batch := kafkaFixtureBatch(0, 0, []kmsg.Record{{Value: []byte("fixture")}})
	peer := kafkaConsumePeer(t, batch, 1, 500*time.Millisecond)
	client, err := ConnectKafka(KafkaConnSpec{BootstrapServers: peer.Address()}, KafkaClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.ConsumeExact(ctx, "fixture", []PartitionStart{{Partition: 0, Offset: 0}})
		done <- err
	}()
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for peer.count(1) == 0 {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("exact read never reached broker")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("cancellation waited for the delayed broker reply")
	}
	if peer.count(8) != 0 || peer.count(11) != 0 {
		t.Fatal("cancelled exact read changed consumer-group state")
	}
}
