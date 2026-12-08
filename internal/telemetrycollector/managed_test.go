package telemetrycollector

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"testing"
	"time"
)

func TestManagedConfigurationPreservesSourceBudgetsAndLoopback(t *testing.T) {
	raw, err := collectorConfiguration("http://127.0.0.1:9000", telemetry.DefaultConfig(), 1234, 1235, 1236)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	exporters := cfg["exporters"].(map[string]any)
	if len(exporters) != 3 {
		t.Fatal(exporters)
	}
	for _, signal := range []string{"traces", "logs", "metrics"} {
		e := exporters["clickhouse/"+signal].(map[string]any)
		if e["endpoint"] != "http://127.0.0.1:9000" || e["database"] != "otto_telemetry" || e["compress"] != "none" || e["timeout"] != "5s" {
			t.Fatal(e)
		}
		q := e["sending_queue"].(map[string]any)
		if q["queue_size"] != float64(16384) || q["num_consumers"] != float64(1) {
			t.Fatal(q)
		}
	}
	if _, err := collectorConfiguration("https://external.invalid", telemetry.DefaultConfig(), 1, 2, 3); err == nil {
		t.Fatal("external collector target")
	}
}
func TestManagedRegistrationClearsOnlyItsOwnIncarnation(t *testing.T) {
	var registration CollectorRegistration
	a := OwnedChildIdentity{PID: 7, Birth: processidentity.Birth{Seconds: 100, Fraction: 1}}
	b := OwnedChildIdentity{PID: 7, Birth: processidentity.Birth{Seconds: 100, Fraction: 2}}
	registration.set(a)
	registration.set(b)
	registration.clear(a)
	if got := registration.Snapshot(); got == nil || *got != b {
		t.Fatal(got)
	}
	registration.clear(b)
	if registration.Snapshot() != nil {
		t.Fatal("identity retained")
	}
}
func TestManagedRuntimeCloseRetainsAndJoinsAcceptedWork(t *testing.T) {
	r := newManagedRuntime(&policyReader{})
	if _, _, err := r.admit(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := r.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, _, err := r.admit(context.Background()); err == nil {
		t.Fatal("late startup admitted")
	}
	r.jobs.Done()
	if err := r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
