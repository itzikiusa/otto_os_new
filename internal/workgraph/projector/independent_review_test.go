package projector

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"github.com/mattn/go-sqlite3"
	"otto/internal/core"
	"otto/internal/sessionmodel"
	"strings"
	"testing"
)

type reviewTraceDriver struct{ probe *trace }

func (d reviewTraceDriver) Open(name string) (driver.Conn, error) {
	c, err := (&sqlite3.SQLiteDriver{}).Open(name)
	if err != nil {
		return nil, err
	}
	return reviewTraceConn{Conn: c, probe: d.probe}, nil
}

type reviewTraceConn struct {
	driver.Conn
	probe *trace
}

func (c reviewTraceConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.probe.record(q)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
func (c reviewTraceConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.probe.record(q)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

// Pinned workgraph_projector.rs:1125-1137: changing a surfaced session
// requires an item UPDATE, but the batched lookup already knows its artifact.
func TestReviewSourceChangedSessionRetainsArtifactProbeBudget(t *testing.T) {
	p, store, repo, probe := fixture(t)
	s := row(t, repo, `{}`, sessionmodel.Agent, false)
	p.ReconcileSessions(context.Background(), "w")
	// The existing source fixture traces Reader only. Observe actual writer
	// statements too, without replacing the store's write admission primitive.
	var seq int
	var name, path string
	if err := store.Reader.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	writerName := "review_projection_writer_" + core.NewID()
	sql.Register(writerName, reviewTraceDriver{probe})
	writer, err := sql.Open(writerName, path+"?_foreign_keys=on&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Writer.Close(); err != nil {
		t.Fatal(err)
	}
	store.Writer = writer
	if _, err := store.Writer.Exec(`UPDATE sessions SET title='renamed' WHERE id=?`, s.ID); err != nil {
		t.Fatal(err)
	}
	probe.take()
	p.ReconcileSessions(context.Background(), "w")
	statements := probe.take()
	updated := false
	for _, q := range statements {
		if strings.Contains(q, "FROM work_artifacts WHERE") {
			t.Fatalf("changed session repeated per-item artifact probe: %v", statements)
		}
		if strings.HasPrefix(q, "UPDATE work_items") {
			updated = true
		}
	}
	if !updated {
		t.Fatalf("changed session failed item update: %v", statements)
	}
}
