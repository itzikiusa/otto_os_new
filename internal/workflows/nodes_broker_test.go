package workflows

import (
	"context"
	"encoding/json"
	"otto/internal/brokers"
	"otto/internal/brokersrepo"
	"otto/internal/secrets"
	"strings"
	"testing"
)

func TestWorkflowBrokerPeekSourceRequestDefaultsAndFixedOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw   string
		limit uint64
	}{
		{`{"cluster_id":"c","topic":"t"}`, 20},
		{`{"cluster_id":"","topic":"","limit":0,"partition":9,"decode":"hex","mask":false,"max_wait_ms":1,"start":{"kind":"earliest"}}`, 0},
		{`{"cluster_id":"c","topic":"t","limit":18446744073709551615}`, 50},
		{`{"cluster_id":"c","topic":"t","limit":1.0}`, 20},
		{`{"cluster_id":"c","topic":"t","limit":-1}`, 20},
	} {
		_, _, req, e := ParseBrokerPeekRequest(json.RawMessage(tc.raw))
		if e != nil || req.Limit != tc.limit || req.Partition != nil || req.Start.Type != "latest" || req.MaxWaitMS == nil || *req.MaxWaitMS != 5000 || req.Decode != brokers.Auto || req.Mask != nil || req.FindFromBeginning || req.KeyFilter != nil || req.ValueFilter != nil {
			t.Fatal(tc, req, e)
		}
	}
	for _, tc := range []struct{ raw, want string }{{`{}`, "broker_peek: missing cluster_id"}, {`{"cluster_id":4,"topic":"x"}`, "broker_peek: missing cluster_id"}, {`{"cluster_id":"c","topic":null}`, "broker_peek: missing topic"}} {
		_, _, _, e := ParseBrokerPeekRequest(json.RawMessage(tc.raw))
		if e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatal(tc, e)
		}
	}
}
func TestWorkflowBrokerPeekSourceReplyProjection(t *testing.T) {
	t.Parallel()
	timestamp := int64(1700000000000)
	raw, logs := brokerPeekReply("topic", brokers.ConsumeResp{Messages: []brokers.KafkaMessage{{Partition: 2, Offset: 9223372036854775807, TimestampMS: &timestamp, Value: &brokers.DecodedPayload{Text: "value", Format: "utf8"}, Headers: []brokers.MessageHeader{{Key: "notforwarded", Value: "secret"}}, SizeBytes: 17}}, Truncated: true, Masked: true})
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil || len(out) != 3 || string(out["topic"]) != `"topic"` || string(out["count"]) != "1" || !strings.Contains(string(out["messages"]), `"key":null`) || !strings.Contains(string(out["messages"]), `"value":"value"`) || !strings.Contains(string(out["messages"]), "9223372036854775807") || strings.Contains(string(raw), "headers") || len(logs) != 1 || logs[0] != "broker_peek: 1 messages from 'topic'" {
		t.Fatal(string(raw), logs)
	}
	empty, _ := brokerPeekReply("topic", brokers.ConsumeResp{})
	if !strings.Contains(string(empty), `"messages":[]`) {
		t.Fatal(string(empty))
	}
}
func TestWorkflowBrokerPeekActualServiceMissingClosedAndAbsentHost(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"absent", "missing", "closed"} {
		t.Run(mode, func(t *testing.T) {
			s, store, _, _ := workflowService(t)
			if mode != "absent" {
				actual, e := brokers.NewService(brokersrepo.NewClusters(store.db), secrets.NewFileStore(t.TempDir()), brokers.ServiceOptions{Lifecycle: context.Background()})
				if e != nil {
					t.Fatal(e)
				}
				s.o.Brokers = actual
				t.Cleanup(func() { s.Close(); actual.Close() })
				if mode == "closed" {
					actual.Close()
				}
			}
			wf, e := store.Create(context.Background(), "w", "Broker", "", "", Graph{Nodes: []Node{{ID: "peek", Kind: "broker_peek", Params: json.RawMessage(`{"cluster_id":"missing-private-cluster","topic":"fixture"}`)}}}, "u")
			if e != nil {
				t.Fatal(e)
			}
			run, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{}`)})
			if e != nil {
				t.Fatal(e)
			}
			got := awaitWorkflow(t, store, run.ID)
			if got.Status != RunError || got.Nodes[0].Error == nil {
				t.Fatal(got)
			}
			if mode == "absent" && !strings.Contains(*got.Nodes[0].Error, "actual broker service unavailable") {
				t.Fatal(got)
			}
			if mode != "absent" && (!strings.Contains(*got.Nodes[0].Error, "broker_peek:") || strings.Contains(*got.Nodes[0].Error, "unsupported workflow")) {
				t.Fatal(got)
			}
		})
	}
}
