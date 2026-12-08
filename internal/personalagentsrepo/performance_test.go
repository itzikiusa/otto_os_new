package personalagentsrepo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"github.com/mattn/go-sqlite3"
	"strings"
	"sync"
	"testing"
)

type statementProbe struct {
	sync.Mutex
	queries []string
	reached chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *statementProbe) take() []string {
	p.Lock()
	defer p.Unlock()
	out := append([]string{}, p.queries...)
	p.queries = nil
	return out
}

type probeDriver struct{ p *statementProbe }

func (d probeDriver) Open(name string) (driver.Conn, error) {
	c, e := (&sqlite3.SQLiteDriver{}).Open(name)
	if e != nil {
		return nil, e
	}
	return &probeConn{Conn: c, p: d.p}, nil
}

type probeConn struct {
	driver.Conn
	p *statementProbe
}

func (c *probeConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.p.Lock()
	c.p.queries = append(c.p.queries, q)
	c.p.Unlock()
	rows, e := c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
	if e != nil {
		return nil, e
	}
	return &probeRows{Rows: rows, p: c.p, q: q}, nil
}

type probeRows struct {
	driver.Rows
	p *statementProbe
	q string
}

func (r *probeRows) Close() error {
	e := r.Rows.Close()
	if r.p.reached != nil && strings.Contains(r.q, "SELECT config_json FROM personal_agent_autonomy") {
		r.p.once.Do(func() { close(r.p.reached); <-r.p.release })
	}
	return e
}
func installProbe(t *testing.T, s *Repo) *statementProbe {
	t.Helper()
	var seq int
	var name, path string
	if e := s.store.Reader.QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); e != nil {
		t.Fatal(e)
	}
	p := &statementProbe{}
	driverName := fmt.Sprintf("otto_personal_probe_%s", strings.ReplaceAll(t.Name(), "/", "_"))
	sql.Register(driverName, probeDriver{p})
	db, e := sql.Open(driverName, "file:"+path+"?mode=ro")
	if e != nil {
		t.Fatal(e)
	}
	old := s.store.Reader
	s.store.Reader = db
	t.Cleanup(func() { s.store.Reader = old; db.Close() })
	return p
}
func TestSourceSchedulerAndBudgetConstantQueryCounts(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	ids := []string{}
	for i := 0; i < 6; i++ {
		a := newTestAgent(t, r)
		ids = append(ids, a.ID)
		for j := 0; j < 2; j++ {
			_, e := r.CreateSchedule(ctx, NewAgentSchedule{AgentID: a.ID, Schedule: []byte(`{"cadence":"interval","every_min":15}`), Enabled: true})
			if e != nil {
				t.Fatal(e)
			}
		}
		for j := 0; j < i; j++ {
			run, e := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: a.WorkspaceID})
			if e != nil {
				t.Fatal(e)
			}
			if j > 0 {
				if e = r.SetRunMode(ctx, run.ID, "proactive", true, nil); e != nil {
					t.Fatal(e)
				}
			}
		}
	}
	p := installProbe(t, r)
	pairs, e := r.ListEnabledSchedules(ctx)
	if e != nil || len(pairs) != 12 {
		t.Fatal(len(pairs), e)
	}
	if qs := p.take(); len(qs) != 2 {
		t.Fatal(qs)
	}
	for _, v := range pairs {
		if v.Schedule.AgentID != v.Agent.ID {
			t.Fatal(v)
		}
	}
	counts, e := r.CountProactiveRunsSince(ctx, ids, "0000")
	if e != nil {
		t.Fatal(e)
	}
	if qs := p.take(); len(qs) != 1 {
		t.Fatal(qs)
	}
	for i, id := range ids {
		if counts[id] != int64(max(i-1, 0)) {
			t.Fatal(i, counts)
		}
		single, err := r.CountRunsSince(ctx, id, "proactive", "0000")
		if err != nil || single != counts[id] {
			t.Fatal(id, single, counts, err)
		}
	}
	p.take()
	counts, e = r.CountProactiveRunsSince(ctx, ids, "9999")
	if e != nil || len(counts) != 0 {
		t.Fatal(counts, e)
	}
	if qs := p.take(); len(qs) != 1 {
		t.Fatal(qs)
	}
	_, e = r.CountProactiveRunsSince(ctx, nil, "0000")
	if e != nil {
		t.Fatal(e)
	}
	if qs := p.take(); len(qs) != 0 {
		t.Fatal(qs)
	}
	if _, e = r.store.Writer.Exec(`UPDATE personal_agents SET enabled=0`); e != nil {
		t.Fatal(e)
	}
	pairs, e = r.ListEnabledSchedules(ctx)
	if e != nil || len(pairs) != 0 {
		t.Fatal(pairs, e)
	}
	if qs := p.take(); len(qs) != 1 {
		t.Fatal(qs)
	}
}
func TestSourceAutonomyCacheQueryBudgetAndRacedRead(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	p := installProbe(t, r)
	_, e := r.Autonomy(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	if qs := p.take(); len(qs) != 1 {
		t.Fatal(qs)
	}
	for i := 0; i < 10; i++ {
		if _, e = r.Autonomy(ctx, a.ID); e != nil {
			t.Fatal(e)
		}
	}
	if qs := p.take(); len(qs) != 0 {
		t.Fatal(qs)
	}
	// Interpose only after actual SQLite produced/closed its row. A concurrent
	// successful source write must prevent this old read from repopulating cache.
	invalidateAutonomy(r.store, a.ID)
	p.reached = make(chan struct{})
	p.release = make(chan struct{})
	done := make(chan error, 1)
	go func() { _, e := r.Autonomy(ctx, a.ID); done <- e }()
	<-p.reached
	cfg := DefaultAgentAutonomy()
	cfg.Rules = append(cfg.Rules, AgentRule{Text: "fresh"})
	if e = r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	close(p.release)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	p.take()
	got, e := r.Autonomy(ctx, a.ID)
	if e != nil || len(got.Rules) != 1 || got.Rules[0].Text != "fresh" {
		t.Fatal(got, e)
	}
	if qs := p.take(); len(qs) != 1 {
		t.Fatal("raced answer was cached", qs)
	}
}
