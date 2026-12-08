package brokers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kmsg"
	"otto/internal/brokersrepo"
)

func TestReplayCheckpointsEvery100AndReportsFinalSaveFailure(t *testing.T) {
	_, _, store := brokerServiceFixtureStore(t)
	ops := brokersrepo.NewOps(store)
	var messages []RawMessage
	for i := int64(0); i < 105; i++ {
		messages = append(messages, RawMessage{Offset: i})
	}
	var id string
	response, err := publishReplay(context.Background(), ops, "fixture", ReplayReq{SourceTopic: "source", TargetTopic: "target"}, messages, func(_ context.Context, replayID string) { id = replayID }, func(ctx context.Context, message RawMessage) (ProduceResp, error) {
		if message.Offset == 100 {
			row, err := ops.GetReplay(ctx, id)
			if err != nil || row.Count != 100 || row.Status != "running" {
				t.Fatal(row, err)
			}
		}
		return ProduceResp{Offset: message.Offset}, nil
	})
	if err != nil || response.Count != 105 || !response.EvidenceSaved {
		t.Fatal(response, err)
	}
	if _, err = store.Writer.ExecContext(context.Background(), "CREATE TRIGGER replay_fixture_final_refusal BEFORE UPDATE ON broker_replays WHEN NEW.status='done' BEGIN SELECT RAISE(FAIL,'owned final-write refusal'); END"); err != nil {
		t.Fatal(err)
	}
	response, err = publishReplay(context.Background(), ops, "fixture", ReplayReq{SourceTopic: "source", TargetTopic: "target"}, []RawMessage{{Offset: 0}}, nil, func(context.Context, RawMessage) (ProduceResp, error) { return ProduceResp{Offset: 42}, nil })
	if err != nil || response.Count != 1 || response.EvidenceSaved || response.Error == nil || !strings.Contains(*response.Error, "Keep the returned evidence; retrying can duplicate messages.") || response.Evidence[0].TargetOffset != 42 {
		t.Fatal(response, err)
	}
}

func TestServiceOwnedReplaySurvivesCallerCancellationAndWritesClosingAudit(t *testing.T) {
	f := newReplayWireFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	f.mu.Lock()
	f.topics["owned-source"] = []kmsg.Record{{OffsetDelta: 0, Value: []byte{1}}, {OffsetDelta: 1, Value: []byte{2}}, {OffsetDelta: 2, Value: []byte{3}}}
	f.topics["owned-target"] = []kmsg.Record{}
	f.beforeProduce = func() { once.Do(func() { close(entered); <-release }) }
	f.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := f.svc.ReplayOwned(ctx, f.cluster.ID, ReplayReq{SourceTopic: "owned-source", TargetTopic: "owned-target", Selector: ReplaySelector{Type: "latest", Count: 3}}, f.user)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("owned replay did not reach broker")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled HTTP waiter remained attached")
	}
	releaseOnce.Do(func() { close(release) })
	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int64
		var status string
		err := f.store.Reader.QueryRowContext(context.Background(), "SELECT count,status FROM broker_replays WHERE cluster_id=?", f.cluster.ID).Scan(&count, &status)
		if err == nil && status == "done" {
			if count != 3 {
				t.Fatal(count)
			}
			var audit int
			if err = f.store.Reader.QueryRowContext(context.Background(), "SELECT count(*) FROM broker_write_audit WHERE cluster_id=? AND operation IN ('replay.start','replay')", f.cluster.ID).Scan(&audit); err != nil {
				t.Fatal(err)
			}
			if audit == 2 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("owned publication/evidence/closing audit did not finish", count, status, err)
		}
		time.Sleep(time.Millisecond)
	}
	f.mu.Lock()
	published := len(f.topics["owned-target"])
	f.mu.Unlock()
	if published != 3 {
		t.Fatal(published)
	}
}

func TestServiceBootMarksOnlyOlderRunningReplaysInterrupted(t *testing.T) {
	base, _, store := brokerServiceFixtureStore(t)
	ops := brokersrepo.NewOps(store)
	old, err := ops.StartReplay(context.Background(), "fixture", "source", "target")
	if err != nil {
		t.Fatal(err)
	}
	if err = ops.UpdateReplay(context.Background(), old.ID, 3, []ReplayEvidence{{TargetOffset: 102}}, "running"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Writer.ExecContext(context.Background(), "UPDATE broker_replays SET created_at='1970-01-01T00:00:00+00:00' WHERE id=?", old.ID); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(brokersrepo.NewClusters(store), base.secrets, ServiceOptions{Ops: ops})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	fresh, err := ops.StartReplay(context.Background(), "fixture", "source", "target")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		row, err := ops.GetReplay(context.Background(), old.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status == "interrupted" {
			if row.Count != 3 {
				t.Fatal(row)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("old running replay not recovered", row)
		}
		time.Sleep(time.Millisecond)
	}
	row, err := ops.GetReplay(context.Background(), fresh.ID)
	if err != nil || row.Status != "running" {
		t.Fatal("boot sweep touched a new replay", row, err)
	}
}
