package automation

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
)

type settleAttemptWitness struct{ attempts atomic.Int32 }

func (w *settleAttemptWitness) Load() int32 { return w.attempts.Load() }

// Register on every existing bounded Writer connection without changing its
// pool. The Go callback witnesses a real trigger execution even when SQLite's
// following RAISE(ABORT) rolls back every SQL-side effect of that statement.
func witnessSettleAttempts(t *testing.T, s *ScheduledService) *settleAttemptWitness {
	t.Helper()
	witness := &settleAttemptWitness{}
	maximum := s.o.Tasks.store.Writer.Stats().MaxOpenConnections
	if maximum <= 0 || maximum > 8 {
		t.Fatal("bounded fixture writer pool required", maximum)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var connections []*sql.Conn
	defer func() {
		for _, conn := range connections {
			_ = conn.Close()
		}
	}()
	for i := 0; i < maximum; i++ {
		conn, err := s.o.Tasks.store.Writer.Conn(ctx)
		must(t, err)
		connections = append(connections, conn)
	}
	for _, conn := range connections {
		must(t, conn.Raw(func(raw any) error {
			sqlite, ok := raw.(*sqlite3.SQLiteConn)
			if !ok {
				return fmt.Errorf("fixture is not actual SQLite: %T", raw)
			}
			return sqlite.RegisterFunc("otto_test_settle_attempt", func() int { witness.attempts.Add(1); return 0 }, false)
		}))
	}
	for _, conn := range connections {
		must(t, conn.Close())
	}
	return witness
}

func TestScheduledSettleWitnessCountsActualAbortedWrites(t *testing.T) {
	s, task, witness := scheduledSettleFault(t)
	defer func() { _, _ = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER IF EXISTS settle_fault`) }()
	served, err := chronotime.ParseRFC3339("2099-10-05T10:02:00Z")
	must(t, err)
	for count := int32(1); count <= 2; count++ {
		if err := SettleSchedule(context.Background(), s.o.Tasks, task, "error", served); err == nil {
			t.Fatal("actual cursor fault not exercised")
		}
		if witness.Load() != count {
			t.Fatal("actual aborted SQLite attempt was not observed", witness.Load(), count)
		}
	}
	row, err := s.o.Tasks.Get(context.Background(), task.ID)
	must(t, err)
	if row.LastRunAt != nil {
		t.Fatal("aborted statements advanced actual cursor")
	}
	_, err = s.o.Tasks.store.Writer.Exec(`DROP TRIGGER settle_fault`)
	must(t, err)
	must(t, SettleSchedule(context.Background(), s.o.Tasks, task, "ok", served))
	row, err = s.o.Tasks.Get(context.Background(), task.ID)
	must(t, err)
	if row.LastRunAt == nil || *row.LastRunAt != served.RFC3339() || witness.Load() != 2 {
		t.Fatal("removed trigger did not restore real persistence", row, witness.Load())
	}
}
