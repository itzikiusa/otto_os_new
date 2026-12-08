package state

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestWriteScopeKeepsIndependentRollbackAndRejectsExpiredNestedAuthority(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec(`CREATE TABLE scope_probe(value TEXT)`); e != nil {
		t.Fatal(e)
	}
	var expired context.Context
	sentinel := errors.New("rollback this transaction only")
	e := s.WithWriteScope(ctx, func(scoped context.Context) error {
		expired = scoped
		if e := s.WithWrite(scoped, func(tx *sql.Tx) error {
			nestedCalled := false
			if e := s.WithWriteScope(scoped, func(context.Context) error { nestedCalled = true; return nil }); !errors.Is(e, errWriteScopeNested) || nestedCalled {
				t.Fatal("nested scope inside active SQL transaction was not rejected", e, nestedCalled)
			}
			_, e := tx.Exec(`INSERT INTO scope_probe VALUES('committed')`)
			return e
		}); e != nil {
			return e
		}
		if e := s.WithWrite(scoped, func(tx *sql.Tx) error {
			if _, e := tx.Exec(`INSERT INTO scope_probe VALUES('rollback')`); e != nil {
				return e
			}
			return sentinel
		}); !errors.Is(e, sentinel) {
			t.Fatal("nested write lost rollback cause", e)
		}
		called := false
		if e := s.WithWriteScope(scoped, func(context.Context) error { called = true; return nil }); !errors.Is(e, errWriteScopeNested) || called {
			t.Fatal("nested scope bypassed admission or deadlocked", e, called)
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	if scalar(t, s.Reader, `SELECT count(*) FROM scope_probe WHERE value='committed'`) != 1 || scalar(t, s.Reader, `SELECT count(*) FROM scope_probe WHERE value='rollback'`) != 0 {
		t.Fatal("scope accidentally merged independent transactions")
	}
	called := false
	if e = s.WithWrite(expired, func(*sql.Tx) error { called = true; return nil }); !errors.Is(e, errWriteScopeExpired) || called {
		t.Fatal("expired scope retained arbitrary writer authority", e, called)
	}
	if e = s.WithWriteScope(expired, func(context.Context) error { called = true; return nil }); !errors.Is(e, errWriteScopeExpired) || called {
		t.Fatal("expired scope was reactivated", e, called)
	}
	if e = s.WithWrite(ctx, func(*sql.Tx) error { return nil }); e != nil {
		t.Fatal("ordinary writer was not released", e)
	}
}

func TestWriteScopeCannotBypassAnotherStoreAndOrdinaryWriterStillBlocks(t *testing.T) {
	s, _ := openTest(t)
	other, _ := openTest(t)
	ctx := context.Background()
	entered, release, joined := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { joined <- other.WithWrite(ctx, func(*sql.Tx) error { close(entered); <-release; return nil }) }()
	<-entered
	defer func() {
		close(release)
		if e := <-joined; e != nil {
			t.Error(e)
		}
	}()
	if e := s.WithWriteScope(ctx, func(scoped context.Context) error {
		blocked, cancel := context.WithTimeout(scoped, 40*time.Millisecond)
		defer cancel()
		called := false
		if e := other.WithWrite(blocked, func(*sql.Tx) error { called = true; return nil }); !errors.Is(e, context.DeadlineExceeded) || called {
			t.Fatal("foreign-store token bypassed canonical writer admission", e, called)
		}
		blockedOwn, cancelOwn := context.WithTimeout(ctx, 40*time.Millisecond)
		defer cancelOwn()
		if e := s.WithWrite(blockedOwn, func(*sql.Tx) error { called = true; return nil }); !errors.Is(e, context.DeadlineExceeded) || called {
			t.Fatal("ordinary unscoped caller bypassed held writer scope", e, called)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}

func TestWriteScopePanicRollsBackAndReleasesCanonicalAdmission(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec(`CREATE TABLE scope_probe(value TEXT)`); e != nil {
		t.Fatal(e)
	}
	var expired context.Context
	func() {
		defer func() {
			if recover() != "owned scope panic" {
				t.Error("scope did not preserve original panic")
			}
		}()
		_ = s.WithWriteScope(ctx, func(scoped context.Context) error {
			expired = scoped
			return s.WithWrite(scoped, func(tx *sql.Tx) error {
				if _, e := tx.Exec(`INSERT INTO scope_probe VALUES('must rollback')`); e != nil {
					return e
				}
				panic("owned scope panic")
			})
		})
	}()
	if scalar(t, s.Reader, `SELECT count(*) FROM scope_probe`) != 0 {
		t.Fatal("scope panic committed partial transaction")
	}
	if e := s.WithWrite(expired, func(*sql.Tx) error { return nil }); !errors.Is(e, errWriteScopeExpired) {
		t.Fatal("panic leaked admission authority", e)
	}
	if e := s.WithWrite(ctx, func(*sql.Tx) error { return nil }); e != nil {
		t.Fatal("panic stranded ordinary canonical writer", e)
	}
}

func TestWriteScopeCancellationBeforeAdmissionNeverCallsFence(t *testing.T) {
	s, _ := openTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	if e := s.WithWriteScope(ctx, func(context.Context) error { called = true; return nil }); !errors.Is(e, context.Canceled) || called {
		t.Fatal("canceled scope acquired persistence authority", e, called)
	}
}
