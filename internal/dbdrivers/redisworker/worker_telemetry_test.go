package redisworker

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
	"otto/internal/telemetry"
)

type redisMeasurementSink struct {
	enabled bool
	spans   []telemetry.SpanRecord
}

func (s *redisMeasurementSink) Enabled() bool                 { return s.enabled }
func (s *redisMeasurementSink) Record(v telemetry.SpanRecord) { s.spans = append(s.spans, v) }
func (s *redisMeasurementSink) RecordDeferredDuringConsent() func(telemetry.SpanRecord) {
	if !s.enabled {
		return nil
	}
	return s.Record
}

func TestRedisWorkerRunUsesOptionalPrivateMeasurement(t *testing.T) {
	for _, tc := range []struct {
		name        string
		measurement json.RawMessage
		workerError bool
		disabled    bool
		want        string
	}{
		{name: "success", measurement: json.RawMessage("{\"duration_ns\":1234567,\"outcome\":\"ok\",\"new_field\":\"private-note\"}"), want: "ok"},
		{name: "worker_error", measurement: json.RawMessage("{\"duration_ns\":1234567,\"outcome\":\"error\"}"), workerError: true, want: "error"},
		{name: "legacy_worker"},
		{name: "unsupported_field_shape", measurement: json.RawMessage("[]")},
		{name: "outcome_mismatch", measurement: json.RawMessage("{\"duration_ns\":1234567,\"outcome\":\"error\"}")},
		{name: "disabled", measurement: json.RawMessage("{\"duration_ns\":1234567,\"outcome\":\"ok\"}"), disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &redisMeasurementSink{enabled: !tc.disabled}
			parent := telemetry.NewSpanRecord("http.post.connections..id..db.query", "database", 0)
			parent.Attributes["private-fixture"] = "private-header"
			ctx := telemetry.Scope(context.Background(), sink, parent)
			observed := make(chan *wireTrace, 1)
			password := "private-password"
			cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Redis, Host: "127.0.0.1", Port: 6379, Password: &password})
			drv, e := New(Options{Start: func(string) (Process, error) {
				p, _ := startFakeRedisWorker(func(req wireRequest) wireResponse {
					observed <- req.Telemetry
					if req.Operation != "run" || req.Query == nil || req.Query.Statement != "GET private-key" ||
						req.Config == nil || req.Config.Password == nil || *req.Config.Password != password {
						t.Error("ordinary request changed")
					}
					if tc.workerError {
						return wireResponse{Error: &wireError{Code: "upstream", Detail: "private-error-text"}, Telemetry: tc.measurement}
					}
					out, _ := json.Marshal(model.QueryResult{Rows: [][]any{{"private-result"}}})
					return wireResponse{Output: out, Telemetry: tc.measurement}
				})
				return p, nil
			}})
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() {
				if e := drv.Shutdown(); e != nil {
					t.Error(e)
				}
			})
			out, e := drv.Run(ctx, cfg, model.QueryRequest{Statement: "GET private-key"})
			if tc.workerError {
				var problem core.Error
				if !errors.As(e, &problem) || problem.Kind != core.Upstream || problem.Detail != "private-error-text" {
					t.Fatal("ordinary worker error changed")
				}
			} else if e != nil || !reflect.DeepEqual(out.Rows, [][]any{{"private-result"}}) {
				t.Fatalf("ordinary query result changed: %v", e)
			}
			metadata := <-observed
			if tc.disabled {
				if metadata != nil {
					t.Fatal("opt-out sent private worker trace metadata")
				}
			} else if metadata == nil || !strings.HasPrefix(metadata.Traceparent, "00-"+parent.TraceID+"-") {
				t.Fatal("worker did not receive the sampled traceparent")
			}
			if tc.want == "" {
				if len(sink.spans) != 0 {
					t.Fatal("absent, malformed or unmatched measurement emitted a trace")
				}
				return
			}
			if len(sink.spans) != 1 {
				t.Fatalf("expected one worker span, got %d", len(sink.spans))
			}
			got := sink.spans[0]
			if got.Name != "plugin.connectors.redis.query" || got.Component != "database" || got.Kind != "client" ||
				got.Status != tc.want || got.DurationMS != 1.234567 || got.TraceID != parent.TraceID ||
				got.ParentSpanID == nil || *got.ParentSpanID != parent.SpanID || len(got.Attributes) != 0 ||
				metadata.Traceparent != "00-"+got.TraceID+"-"+got.SpanID+"-01" {
				t.Fatal("worker span lost measured outcome, parent, or allowlist")
			}
		})
	}
}
