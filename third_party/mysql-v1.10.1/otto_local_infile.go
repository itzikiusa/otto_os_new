// Copyright 2026 Otto contributors.
// This Source Code Form is subject to the Mozilla Public License, v. 2.0.
package mysql

import (
	"bytes"
	"errors"
	"sync"
)

type localInfileGrant struct {
	name string
	data []byte
}
type localInfileAuthority struct {
	mu              sync.Mutex
	pending, active *localInfileGrant
}

func eraseGrant(g *localInfileGrant) {
	if g != nil {
		clear(g.data)
	}
}

// AuthorizeLocalInfile owns a private copy for the next text command on this
// connection. Use only inside database/sql.Conn.Raw with that connection held.
// An ordinary shared connection has LocalInfile disabled and cannot be granted.
func (mc *mysqlConn) AuthorizeLocalInfile(name string, data []byte) error {
	a := &mc.localInfile
	a.mu.Lock()
	defer a.mu.Unlock()
	if mc.cfg == nil || !mc.cfg.LocalInfile || mc.closed.Load() {
		return errors.New("LOCAL INFILE is disabled on this connection")
	}
	if len(data) > 100*1024*1024 {
		return errors.New("LOCAL INFILE exceeds 100 MiB")
	}
	eraseGrant(a.pending)
	eraseGrant(a.active)
	a.pending = &localInfileGrant{name: name, data: bytes.Clone(data)}
	a.active = nil
	return nil
}

// ClearLocalInfile removes both pending and current command authority. It is
// safe during cancellation cleanup and does not touch another connection.
func (mc *mysqlConn) ClearLocalInfile() {
	a := &mc.localInfile
	a.mu.Lock()
	defer a.mu.Unlock()
	eraseGrant(a.pending)
	eraseGrant(a.active)
	a.pending = nil
	a.active = nil
}
func (mc *mysqlConn) beginLocalInfileCommand(command byte) {
	a := &mc.localInfile
	a.mu.Lock()
	defer a.mu.Unlock()
	eraseGrant(a.active)
	a.active = nil
	if command == comQuery {
		a.active = a.pending
		a.pending = nil
	} else {
		eraseGrant(a.pending)
		a.pending = nil
	}
}
func (mc *mysqlConn) takeLocalInfile(name string) ([]byte, error) {
	a := &mc.localInfile
	a.mu.Lock()
	defer a.mu.Unlock()
	g := a.active
	a.active = nil
	if mc.cfg == nil || !mc.cfg.LocalInfile || g == nil {
		return nil, errors.New("LOCAL INFILE has no connection-local authorization")
	}
	if g.name != name {
		eraseGrant(g)
		return nil, errors.New("LOCAL INFILE filename does not match connection-local authorization")
	}
	return g.data, nil
}

// NoBackslashEscapes reports the last server-status flag without issuing an
// observer SELECT, which would change ROW_COUNT()/FOUND_ROWS() for user SQL.
func (mc *mysqlConn) NoBackslashEscapes() bool { return mc.status&statusNoBackslashEscapes != 0 }
