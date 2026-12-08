package brokers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/twmb/franz-go/pkg/kmsg"
)

func TestConsumeHTTPReqExactOffsetsDecodeAndGrouping(t *testing.T) {
	// Exact TopicsTab untruncated re-fetch payload (no `start` field).
	raw := `{"exact_offsets":[{"partition":0,"offset":3},{"partition":0,"offset":1},{"partition":0,"offset":3},{"partition":2,"offset":7}],"limit":3,"decode":"auto","preview":false}`
	var httpReq ConsumeHTTPReq
	if err := json.Unmarshal([]byte(raw), &httpReq); err != nil {
		t.Fatalf("unmarshal exact_offsets failed: %v", err)
	}
	if httpReq.Req.Limit != 3 || httpReq.Req.Decode != Auto || httpReq.Opts.Preview {
		t.Fatalf("unexpected decoded req/opts: %+v", httpReq)
	}
	if httpReq.Opts.ExactOffsets == nil || len(*httpReq.Opts.ExactOffsets) != 4 {
		t.Fatalf("missing exact_offsets: %+v", httpReq.Opts.ExactOffsets)
	}
	grouped := groupExactOffsets(*httpReq.Opts.ExactOffsets)
	if len(grouped) != 2 || len(grouped[0]) != 2 || grouped[0][0] != 1 || grouped[0][1] != 3 || len(grouped[2]) != 1 || grouped[2][0] != 7 {
		t.Fatalf("unexpected grouped exact_offsets: %+v", grouped)
	}

	// Malformed exact_offsets entry fails strict serde validation.
	for _, bad := range []string{
		`{"exact_offsets":[{"partition":"0","offset":1}]}`,
		`{"exact_offsets":[{"partition":0}]}`,
		`{"exact_offsets":"invalid"}`,
	} {
		var r ConsumeHTTPReq
		if err := json.Unmarshal([]byte(bad), &r); err == nil {
			t.Fatalf("expected error for malformed exact_offsets %s", bad)
		}
	}
}

func TestServiceConsumeExactOffsetsFetchesOnlyRequestedRecordsUntruncated(t *testing.T) {
	svc, user := brokerServiceFixture(t)
	longVal := []byte(`{"id":3,"padding":"` + strings.Repeat("z", PreviewBytes+512) + `"}`)
	batch := kafkaFixtureBatch(0, 4, []kmsg.Record{
		{OffsetDelta: 0, Key: []byte("k0"), Value: []byte("v0")},
		{OffsetDelta: 1, Key: []byte("k1"), Value: []byte("v1")},
		{OffsetDelta: 2, Key: []byte("k2"), Value: []byte("v2")},
		{OffsetDelta: 3, Key: []byte("k3"), Value: longVal},
		{OffsetDelta: 4, Key: []byte("k4"), Value: []byte("v4")},
	})
	peer := kafkaConsumePeer(t, batch, 5)
	cluster := serviceCluster(t, svc, user, peer.Address())

	wait := uint64(1000)
	// Request offsets 1, 3, and out-of-range 99 (simulating retention/missing offset).
	targets := []PartitionStart{
		{Partition: 0, Offset: 3},
		{Partition: 0, Offset: 1},
		{Partition: 0, Offset: 99},
	}
	result, err := svc.ConsumeWith(context.Background(), cluster.ID, "fixture", ConsumeReq{
		Limit:     3,
		Decode:    Auto,
		MaxWaitMS: &wait,
	}, ConsumeOpts{
		Preview:      false,
		ExactOffsets: &targets,
	})
	if err != nil {
		t.Fatalf("ConsumeWith exact_offsets failed: %v", err)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("expected exactly 2 matching messages (offsets 1 and 3), got %d: %+v", len(result.Messages), result.Messages)
	}
	if result.Messages[0].Offset != 1 || result.Messages[0].Value == nil || result.Messages[0].Value.Text != "v1" {
		t.Fatalf("unexpected first exact message: %+v", result.Messages[0])
	}
	if result.Messages[1].Offset != 3 || result.Messages[1].Value == nil || result.Messages[1].Value.Truncated || len(result.Messages[1].Value.Text) <= PreviewBytes {
		t.Fatalf("expected untruncated full payload for offset 3, got %+v", result.Messages[1])
	}

	// Empty exact_offsets returns empty list cleanly.
	empty := []PartitionStart{}
	emptyRes, err := svc.ConsumeWith(context.Background(), cluster.ID, "fixture", ConsumeReq{Limit: 10, Decode: Auto, MaxWaitMS: &wait}, ConsumeOpts{ExactOffsets: &empty})
	if err != nil || len(emptyRes.Messages) != 0 {
		t.Fatalf("expected empty exact_offsets response, got %+v err=%v", emptyRes, err)
	}

	// Over-limit exact_offsets (>5000) is rejected.
	tooMany := make([]PartitionStart, 5001)
	if _, err := svc.ConsumeWith(context.Background(), cluster.ID, "fixture", ConsumeReq{Limit: 10, Decode: Auto}, ConsumeOpts{ExactOffsets: &tooMany}); err == nil || !strings.Contains(err.Error(), "at most 5000") {
		t.Fatalf("expected cap error for >5000 exact_offsets, got %v", err)
	}
}
