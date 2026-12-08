package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"testing"

	"otto/internal/state"
)

func confirmationFixture(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	s, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := adminDBPath(ctx, s)
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	if _, err = s.Writer.Exec(`CREATE TABLE confirmation_preserve(id INTEGER PRIMARY KEY, value TEXT); INSERT INTO confirmation_preserve VALUES(1,'original')`); err != nil {
		s.Close()
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}
func obstructConfirmation(t *testing.T, p string) {
	t.Helper()
	if err := os.Remove(p + ".compact-swapped"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p+".compact-swapped", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p+".compact-swapped/hold", []byte("deterministic unlink failure"), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestOfflineBootConfirmationFailureClosesAndPreservesRecovery(t *testing.T) {
	ctx := context.Background()
	p := confirmationFixture(t)
	if err := state.RequestCompaction(p); err != nil {
		t.Fatal(err)
	}
	var captured *state.Store
	var original, replacement []byte
	opened, err := openDaemonStateWithCompactionUsing(ctx, p, nil, func(ctx context.Context, p string) (*state.Store, error) {
		s, e := state.Open(ctx, p)
		if e != nil {
			return nil, e
		}
		captured = s
		if _, e = s.Writer.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); e != nil {
			s.Close()
			t.Fatal(e)
		}
		original, e = os.ReadFile(p + ".precompact")
		if e != nil {
			s.Close()
			t.Fatal(e)
		}
		replacement, e = os.ReadFile(p)
		if e != nil {
			s.Close()
			t.Fatal(e)
		}
		obstructConfirmation(t, p)
		return s, nil
	})
	if opened != nil || err == nil {
		t.Errorf("unconfirmed swap admitted a writable store: store=%v error=%v", opened != nil, err)
	}
	if captured == nil {
		t.Fatal("real compacted DB was not opened")
	}
	if e := captured.Writer.PingContext(ctx); e == nil {
		t.Error("failed boot left writer pool open")
	}
	if e := captured.Reader.PingContext(ctx); e == nil {
		t.Error("failed boot left reader pool open")
	}
	captured.Close()
	for suffix, want := range map[string][]byte{"": replacement, ".precompact": original} {
		got, e := os.ReadFile(p + suffix)
		if e != nil || !bytes.Equal(got, want) {
			t.Errorf("confirmation failure changed recovery bytes %q: %v", suffix, e)
		}
	}
	// Remove only the test's synthetic obstruction and restore the pending marker.
	if e := os.Remove(p + ".compact-swapped/hold"); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(p + ".compact-swapped"); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p+".compact-swapped", []byte("recover"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := openDaemonStateWithCompaction(ctx, p, nil)
	if e != nil {
		t.Fatal(e)
	}
	var value string
	if e = s.Reader.QueryRow("SELECT value FROM confirmation_preserve WHERE id=1").Scan(&value); e != nil || value != "original" {
		s.Close()
		t.Fatal("rollback lost original", value, e)
	}
	if _, e = s.Writer.Exec("INSERT INTO confirmation_preserve VALUES(2,'acknowledged')"); e != nil {
		s.Close()
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = openDaemonStateWithCompaction(ctx, p, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.Reader.QueryRow("SELECT value FROM confirmation_preserve WHERE id=2").Scan(&value); e != nil || value != "acknowledged" {
		t.Fatal("next boot lost accepted write", value, e)
	}
}
func TestOfflineBootUnresolvedRollbackRefusesOpen(t *testing.T) {
	p := confirmationFixture(t)
	if e := os.WriteFile(p+".compact-swapped", nil, 0600); e != nil {
		t.Fatal(e)
	}
	obstructConfirmation(t, p)
	called := false
	opened, err := openDaemonStateWithCompactionUsing(context.Background(), p, nil, func(context.Context, string) (*state.Store, error) {
		called = true
		return nil, errors.New("opener must not run")
	})
	if called || opened != nil || err == nil {
		t.Fatalf("unresolved rollback reached opener: called=%v store=%v error=%v", called, opened != nil, err)
	}
}
func TestOfflineBootNoPendingSwapSucceeds(t *testing.T) {
	p := confirmationFixture(t)
	if state.ConfirmOfflineCompaction(p) {
		t.Fatal("fixture unexpectedly pending")
	}
	s, err := openDaemonStateWithCompaction(context.Background(), p, nil)
	if err != nil || s == nil {
		t.Fatalf("ordinary no-marker startup: %v", err)
	}
	s.Close()
}

var confirmationReaderClose = errors.New("confirmation reader close failure")
var confirmationWriterClose = errors.New("confirmation writer close failure")

type confirmationCloseDriver struct{}
type confirmationCloseConn struct{ err error }

func (confirmationCloseDriver) Open(name string) (driver.Conn, error) {
	if name == "reader" {
		return confirmationCloseConn{confirmationReaderClose}, nil
	}
	return confirmationCloseConn{confirmationWriterClose}, nil
}
func (c confirmationCloseConn) Close() error                      { return c.err }
func (confirmationCloseConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (confirmationCloseConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }
func init()                                                       { sql.Register("confirmation_close_failure", confirmationCloseDriver{}) }
func TestOfflineBootConfirmationFailureJoinsCloseErrors(t *testing.T) {
	p := confirmationFixture(t)
	if err := state.RequestCompaction(p); err != nil {
		t.Fatal(err)
	}
	opened, err := openDaemonStateWithCompactionUsing(context.Background(), p, nil, func(context.Context, string) (*state.Store, error) {
		obstructConfirmation(t, p)
		reader, e := sql.Open("confirmation_close_failure", "reader")
		if e != nil {
			t.Fatal(e)
		}
		writer, e := sql.Open("confirmation_close_failure", "writer")
		if e != nil {
			reader.Close()
			t.Fatal(e)
		}
		if e = reader.Ping(); e != nil {
			t.Fatal(e)
		}
		if e = writer.Ping(); e != nil {
			t.Fatal(e)
		}
		return &state.Store{Reader: reader, Writer: writer}, nil
	})
	if opened != nil {
		opened.Close()
		t.Error("unconfirmed store returned")
	}
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) || !errors.Is(err, confirmationReaderClose) || !errors.Is(err, confirmationWriterClose) {
		t.Fatalf("confirmation/close error identities not joined: %v", err)
	}
}
