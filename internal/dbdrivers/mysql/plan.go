package mysql

import (
	"bytes"
	"context"
	"encoding/json"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/plan"
	"otto/internal/serdejson"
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
func (c *catalog) queryPlan(ctx context.Context, cfg model.Config, statement string, node *string) (model.DBQueryPlan, error) {
	statement = strings.TrimRight(strings.TrimSpace(statement), ";")
	if statement == "" {
		return model.DBQueryPlan{}, invalid("empty statement")
	}
	ctx, cancel := cfg.Context(ctx)
	defer cancel()
	lease, e := c.p.lease(ctx, cfg)
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	defer lease.Close()
	session, e := acquireScoped(ctx, lease, effectiveDB(trimmedNode(node), cfg), nil)
	if e != nil {
		return model.DBQueryPlan{}, e
	}
	defer session.Close()
	if _, e = session.Conn.ExecContext(ctx, "START TRANSACTION READ ONLY"); e != nil {
		return model.DBQueryPlan{}, upstream(e)
	}
	defer func() {
		if _, e := session.Conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); e != nil {
			session.Retire = true
		}
	}()
	var value string
	if e = session.Conn.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+statement).Scan(&value); e != nil {
		return model.DBQueryPlan{}, upstream(e)
	}
	raw, e := serdejson.ParseValue([]byte(value))
	if e != nil {
		return model.DBQueryPlan{}, invalid("parse EXPLAIN JSON: " + e.Error())
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if e = decoder.Decode(&parsed); e != nil {
		return model.DBQueryPlan{}, invalid("parse EXPLAIN JSON: " + e.Error())
	}
	return model.DBQueryPlan{Engine: "mysql", Root: plan.FromMySQLJSON(parsed), Raw: parsed}, nil
}
