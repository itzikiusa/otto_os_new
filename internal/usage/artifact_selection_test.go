package usage

import (
	"context"
	"errors"
	"testing"
)

func TestSelectedArtifactUsesExistingLoaderChoiceWithoutAnalyticsAvailability(t *testing.T) {
	engine := &Engine{ctx: context.Background()}
	engine.selectedArtifact.publish("/captured/existing/clickhouse", nil)
	got, e := engine.SelectedClickHouseArtifact(context.Background())
	if e != nil || got != "/captured/existing/clickhouse" || engine.Available() {
		t.Fatal(got, e)
	}
	engine.selectedArtifact.publish("/captured/reselected/clickhouse", nil)
	got, e = engine.SelectedClickHouseArtifact(context.Background())
	if e != nil || got != "/captured/reselected/clickhouse" {
		t.Fatal(got, e)
	}
}
func TestSelectedArtifactWaiterCancellationDoesNotReplaceLoaderOwner(t *testing.T) {
	engine := &Engine{ctx: context.Background()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := engine.SelectedClickHouseArtifact(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	engine.selectedArtifact.publish("/original/loader/choice", nil)
	got, e := engine.SelectedClickHouseArtifact(context.Background())
	if e != nil || got != "/original/loader/choice" {
		t.Fatal(got, e)
	}
	failure := errors.New("original loader failed")
	engine.selectedArtifact.publish("", failure)
	if _, e := engine.SelectedClickHouseArtifact(context.Background()); !errors.Is(e, failure) {
		t.Fatal(e)
	}
}

func TestSelectedArtifactEngineCancellationJoinsItsCallback(t *testing.T) {
	owner, cancel := context.WithCancel(context.Background())
	engine := &Engine{ctx: owner}
	cancel()
	if _, e := engine.SelectedClickHouseArtifact(context.Background()); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	engine.selectedArtifact.publish("/previous/selection", nil)
	if _, e := engine.SelectedClickHouseArtifact(context.Background()); !errors.Is(e, context.Canceled) {
		t.Fatal("closed owner served an already-known selection", e)
	}
}
