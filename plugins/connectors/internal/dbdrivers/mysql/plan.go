package mysql

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/plan"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"strings"
)

func effectiveDB(active *string, cfg model.Config) *string {
	if active != nil {
		return active
	}
	if cfg.Database != nil && *cfg.Database != "" {
		return cfg.Database
	}
	return nil
}
func trimmedNode(node *string) *string {
	if node == nil {
		return nil
	}
	s := strings.TrimSpace(*node)
	if s == "" {
		return nil
	}
	return &s
}
func (c *catalog) queryPlan(ctx context.Context, cfg model.Config, statement string, node *string, mysqlOnly bool) (*model.DBQueryPlan, error) {
	statement = strings.TrimRight(strings.TrimSpace(statement), ";")
	if statement == "" {
		return nil, invalid("empty statement")
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	lease, e := c.p.lease(ctx, cfg)
	if e != nil {
		return nil, e
	}
	defer lease.Close()
	session, e := acquireScopedSession(ctx, lease, effectiveDB(trimmedNode(node), cfg), nil, mysqlOnly)
	if e != nil {
		return nil, e
	}
	defer session.Close()
	if mysqlOnly && (session.serverVersion == "" || strings.Contains(strings.ToLower(session.serverVersion), "mariadb")) {
		return nil, nil
	}
	if _, e = session.Conn.ExecContext(ctx, "START TRANSACTION READ ONLY"); e != nil {
		return nil, upstream(e)
	}
	defer func() {
		if _, e := session.Conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); e != nil {
			session.Retire = true
		}
	}()
	// The session permits script execution. Use a server-prepared statement
	// so EXPLAIN cannot be followed by another SQL command.
	explain, e := session.Conn.PrepareContext(ctx, "EXPLAIN FORMAT=JSON "+statement)
	if e != nil {
		return nil, upstream(e)
	}
	defer explain.Close()
	var value string
	if e = explain.QueryRowContext(ctx).Scan(&value); e != nil {
		return nil, upstream(e)
	}
	raw, e := serdejson.ParseValue([]byte(value))
	if e != nil {
		return nil, invalid("parse EXPLAIN JSON: " + e.Error())
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if e = decoder.Decode(&parsed); e != nil {
		return nil, invalid("parse EXPLAIN JSON: " + e.Error())
	}
	return &model.DBQueryPlan{Engine: "mysql", Root: plan.FromMySQLJSON(parsed), Raw: parsed}, nil
}
