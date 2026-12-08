package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	dbformat "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/format"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"io"
	"strconv"
	"strings"
	"time"
)

func acquireConn(ctx context.Context, lease *poolLease, wait time.Duration) (*sql.Conn, error) {
	acquire, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	conn, e := lease.DB.Conn(acquire)
	if e != nil {
		if errors.Is(e, context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, core.Error{Kind: core.Upstream, Detail: dbformat.PoolBusyMessage(6, wait)}
		}
		return nil, upstream(e)
	}
	return conn, nil
}

type scopedSession struct {
	Conn          *sql.Conn
	Retire        bool
	token         *model.CancelToken
	serverVersion string
}

func (s *scopedSession) Close() {
	if s == nil || s.Conn == nil {
		return
	}
	s.token.RetireHandle()
	if s.Retire {
		_ = s.Conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = s.Conn.Close()
}
func acquireScoped(ctx context.Context, lease *poolLease, db *string, token *model.CancelToken) (*scopedSession, error) {
	return acquireScopedSession(ctx, lease, db, token, false)
}

func acquireScopedSession(ctx context.Context, lease *poolLease, db *string, token *model.CancelToken, readServerVersion bool) (*scopedSession, error) {
	conn, e := acquireConn(ctx, lease, 10*time.Second)
	if e != nil {
		return nil, e
	}
	for attempt := 0; attempt <= 6; attempt++ {
		hasDefault := false
		var id *uint64
		var serverVersion string
		e = conn.Raw(func(raw any) error {
			setup := sessionSetupSQL(db)
			if readServerVersion {
				setup += ", VERSION()"
			}
			rows, e := raw.(driver.QueryerContext).QueryContext(ctx, setup, nil)
			if e != nil {
				return e
			}
			defer rows.Close()
			var last []driver.Value
			for {
				values := make([]driver.Value, len(rows.Columns()))
				e = rows.Next(values)
				if e == io.EOF {
					break
				}
				if e != nil {
					return e
				}
				last = append([]driver.Value(nil), values...)
				if len(last) > 1 {
					hasDefault = last[1] != nil
				}
				if len(last) > 0 {
					if n, e := strconv.ParseUint(strings.TrimSpace(text(last[0])), 10, 64); e == nil {
						v := n
						id = &v
					}
				}
				if readServerVersion && len(last) > 2 {
					serverVersion = text(last[2])
				}
			}
			return nil
		})
		if e != nil {
			conn.Close()
			return nil, upstream(e)
		}
		if db != nil || !hasDefault {
			if token != nil && id != nil {
				token.Set(model.QueryHandle{Kind: model.MysqlConnID, ID: *id})
			}
			return &scopedSession{Conn: conn, token: token, serverVersion: serverVersion}, nil
		}
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
		conn, e = acquireConn(ctx, lease, 10*time.Second)
		if e != nil {
			return nil, e
		}
	}
	conn.Close()
	return nil, upstream(errors.New("mysql: could not obtain a session without a default database"))
}
