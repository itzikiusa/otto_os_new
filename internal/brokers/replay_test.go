package brokers

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/brokersrepo"
	"otto/internal/core"
)

func TestSourceReplayNthFailurePersistsAcknowledgedPrefixAndStops(t *testing.T) {
	_, _, store := brokerServiceFixtureStore(t)
	ops := brokersrepo.NewOps(store)
	req := ReplayReq{SourceTopic: "source", TargetTopic: "target", Selector: ReplaySelector{Type: "latest", Count: 3}}
	messages := []RawMessage{{Offset: 0, Value: []byte{42}}, {Offset: 1, Value: []byte{42}}, {Offset: 2, Value: []byte{42}}}
	var sent []int64
	var started string
	response, err := publishReplay(context.Background(), ops, "isolated", req, messages, func(ctx context.Context, id string) {
		if len(sent) != 0 {
			t.Fatal("intent not recorded before send")
		}
		row, err := ops.GetReplay(ctx, id)
		if err != nil || row.Status != "running" {
			t.Fatal(row, err)
		}
		started = id
	}, func(_ context.Context, message RawMessage) (ProduceResp, error) {
		sent = append(sent, message.Offset)
		if message.Offset == 1 {
			return ProduceResp{}, core.Error{Kind: core.Upstream, Detail: "injected send failure"}
		}
		return ProduceResp{Partition: 0, Offset: 100 + message.Offset}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if started != response.ReplayID {
		t.Fatal(started, response.ReplayID)
	}
	if !reflect.DeepEqual(sent, []int64{0, 1}) {
		t.Fatal(sent)
	}
	if response.Count != 1 {
		t.Fatal(response.Count)
	}
	if response.Error == nil || !strings.Contains(*response.Error, "retrying can duplicate") {
		t.Fatal(response.Error)
	}
	if !response.EvidenceSaved {
		t.Fatal("ack evidence not saved")
	}
	saved, err := ops.GetReplay(context.Background(), response.ReplayID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Count != 1 {
		t.Fatal(saved.Count)
	}
	if saved.Status != "failed" {
		t.Fatal(saved.Status)
	}
	var evidence []ReplayEvidence
	if err = json.Unmarshal([]byte(saved.EvidenceJSON), &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence[0].Offset != 0 {
		t.Fatal(evidence)
	}
	if evidence[0].TargetOffset != 100 {
		t.Fatal(evidence)
	}
}

func TestSourceReplayDroppedPublishStoresAllAcknowledgmentsAsInterrupted(t *testing.T) {
	_, _, store := brokerServiceFixtureStore(t)
	ops := brokersrepo.NewOps(store)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var messages []RawMessage
	for i := int64(0); i < 10; i++ {
		messages = append(messages, RawMessage{Offset: i, Value: []byte{1}})
	}
	started, fourth := make(chan string, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := publishReplay(ctx, ops, "isolated", ReplayReq{SourceTopic: "source", TargetTopic: "target", Selector: ReplaySelector{Type: "latest", Count: 10}}, messages,
			func(_ context.Context, id string) { started <- id },
			func(ctx context.Context, message RawMessage) (ProduceResp, error) {
				if message.Offset >= 3 {
					close(fourth)
					<-ctx.Done()
					return ProduceResp{}, ctx.Err()
				}
				return ProduceResp{Offset: 100 + message.Offset}, nil
			})
		done <- err
	}()
	id := <-started
	select {
	case <-fourth:
	case <-time.After(time.Second):
		t.Fatal("4th send did not become pending")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	saved, err := ops.GetReplay(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != "interrupted" {
		t.Fatal(saved.Status)
	}
	if saved.Count != 3 {
		t.Fatal(saved.Count)
	}
	var evidence []ReplayEvidence
	if err = json.Unmarshal([]byte(saved.EvidenceJSON), &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence[2].TargetOffset != 102 {
		t.Fatal(evidence)
	}
}

func TestReplayEvidenceIntentFailureRefusesBeforeAnySend(t *testing.T) {
	_, _, store := brokerServiceFixtureStore(t)
	if _, err := store.Writer.ExecContext(context.Background(), "CREATE TRIGGER replay_fixture_refusal BEFORE INSERT ON broker_replays BEGIN SELECT RAISE(FAIL,'owned fixture refusal'); END"); err != nil {
		t.Fatal(err)
	}
	ops := brokersrepo.NewOps(store)
	sent := false
	response, err := publishReplay(context.Background(), ops, "isolated", ReplayReq{SourceTopic: "source", TargetTopic: "target"}, []RawMessage{{Value: []byte{1}}}, func(context.Context, string) { t.Fatal("on_start ran without intent") }, func(context.Context, RawMessage) (ProduceResp, error) { sent = true; return ProduceResp{}, nil })
	if err != nil || sent || response.Count != 0 || response.EvidenceSaved || response.Error == nil || !strings.Contains(*response.Error, "No messages were published.") {
		t.Fatal(response, err, sent)
	}
}

func TestReplayTransformPreservesNullableBinaryBytesAndOriginalPreview(t *testing.T) {
	key, value := []byte("original\x00\x00"), []byte{0, 255, 127}
	setKey, header := "", [2]string{"duplicate", "changed"}
	message := RawMessage{Partition: 2, Offset: 7, Key: key, Value: value, Headers: []RawHeader{{Key: "duplicate", Value: nil}, {Key: "duplicate", Value: []byte{255}}, {Key: "empty", Value: []byte{}}, {Key: "null", Value: nil}}}
	var sent RawMessage
	response, err := publishReplay(context.Background(), nil, "isolated", ReplayReq{SourceTopic: "source", TargetTopic: "target", Transform: &ReplayTransform{SetKey: &setKey, AddHeader: &header}}, []RawMessage{message}, nil, func(_ context.Context, m RawMessage) (ProduceResp, error) {
		sent = m
		return ProduceResp{Partition: 3, Offset: 99}, nil
	})
	if err != nil || response.EvidenceSaved || response.Count != 1 {
		t.Fatal(response, err)
	}
	if sent.Key == nil || len(sent.Key) != 0 || !reflect.DeepEqual(sent.Value, value) || len(sent.Headers) != 4 || string(sent.Headers[0].Value) != "changed" || !reflect.DeepEqual(sent.Headers[1].Value, []byte{255}) || sent.Headers[2].Value == nil || sent.Headers[3].Value != nil {
		t.Fatal("nullable/binary transform changed unrelated data")
	}
	if response.Evidence[0].KeyPreview == nil || *response.Evidence[0].KeyPreview != "original" || response.Evidence[0].Partition != 2 || response.Evidence[0].Offset != 7 || response.Evidence[0].TargetPartition != 3 || response.Evidence[0].TargetOffset != 99 {
		t.Fatal(response.Evidence)
	}
}

func TestSourceReplaySelectionDropsCompactedGapsAndWrongPartitions(t *testing.T) {
	messages := []RawMessage{{Partition: 0, Offset: 9}, {Partition: 0, Offset: 10}, {Partition: 0, Offset: 12}, {Partition: 0, Offset: 17}, {Partition: 1, Offset: 11}}
	selected := replaySelection(ReplaySelector{Type: "offset_range", Partition: 0, From: 10, To: 12}, messages)
	var got [][2]int64
	for _, message := range selected {
		got = append(got, [2]int64{int64(message.Partition), message.Offset})
	}
	if !reflect.DeepEqual(got, [][2]int64{{0, 10}, {0, 12}}) {
		t.Fatal(got)
	}
}

func TestSourceReplayInvalidSelectorsFailBeforeClusterLookup(t *testing.T) {
	svc, _ := brokerServiceFixture(t)
	for _, selector := range []ReplaySelector{{Type: "latest", Count: 0}, {Type: "latest", Count: 5001}, {Type: "timestamp", Limit: 5001}, {Type: "offset_range", Partition: 0, From: 0, To: 5000}, {Type: "offset_range", Partition: 0, From: 9, To: 3}, {Type: "offset_range", Partition: -1, From: 0, To: 3}, {Type: "offset_range", Partition: 0, From: -1, To: 3}} {
		_, err := svc.Replay(context.Background(), "missing-cluster", ReplayReq{SourceTopic: "source", TargetTopic: "target", Selector: selector, Confirm: true}, "tester")
		var problem core.Error
		if !errors.As(err, &problem) || problem.Kind != core.Invalid {
			t.Fatal(selector, err)
		}
	}
}
