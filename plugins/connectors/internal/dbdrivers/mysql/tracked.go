package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"math"
	"strings"
	"time"
)

func configFlag(cfg model.Config, key string) bool {
	var b bool
	return json.Unmarshal(cfg.Params[key], &b) == nil && b
}
func localFileLease(base *poolOwner) (*poolLease, error) {
	cfg := base.config.Clone()
	cfg.LocalInfile = true
	connector, e := native.NewConnector(cfg)
	if e != nil {
		return nil, upstream(e)
	}
	db := sql.OpenDB(setupConnector{base: connector, tz: base.tz})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(300 * time.Second)
	db.SetConnMaxLifetime(30 * time.Minute)
	owner := newPoolOwner(db)
	owner.config = cfg
	owner.connector = connector
	owner.tz = base.tz
	lease := owner.pin()
	owner.drop(true, false)
	return lease, nil
}
func timeoutDuration(ms uint64) time.Duration {
	if ms > uint64(math.MaxInt64/int64(time.Millisecond)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ms) * time.Millisecond
}

func (p *poolManager) runTracked(ctx context.Context, parser sqlast.Parser, cfg model.Config, req model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	if e := cfg.Check(); e != nil {
		return model.QueryResult{}, e
	}
	local := configFlag(cfg, "__mysql_local_infile_authorized")
	needs, e := RequiresLocalInfile(ctx, parser, req.Statement)
	if e != nil {
		return model.QueryResult{}, e
	}
	if needs && !local {
		return model.QueryResult{}, core.Error{Kind: core.Forbidden, Detail: "LOCAL INFILE requires authorized access to files on the Otto host"}
	}
	if token == nil {
		token = &model.CancelToken{}
	}
	executionCtx, cancel := cfg.Context(ctx)
	defer cancel()
	run := func() (model.QueryResult, error) {
		if !configFlag(cfg, "__read_only_execution") && strings.TrimSpace(req.Statement) == "" {
			return model.QueryResult{}, invalid("empty statement")
		}
		base, e := p.lease(executionCtx, cfg)
		if e != nil {
			return model.QueryResult{}, e
		}
		defer base.Close()
		if configFlag(cfg, "__read_only_execution") {
			return governedRead(executionCtx, parser, base, cfg, req, token)
		}
		lease := base
		if local {
			lease, e = localFileLease(base.owner)
			if e != nil {
				return model.QueryResult{}, e
			}
			defer lease.Close()
		}
		maxRows := uint64(1000)
		if req.MaxRows != nil {
			maxRows = *req.MaxRows
		}
		retire := local || req.TimeoutMS != nil && *req.TimeoutMS > 0
		return runScript(executionCtx, parser, lease, strings.TrimSpace(req.Statement), req, maxRows, effectiveDB(req.ScopeDatabase(), cfg), token, retire, local)
	}
	if req.TimeoutMS == nil || *req.TimeoutMS == 0 {
		return run()
	}
	type outcome struct {
		result model.QueryResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() { r, e := run(); done <- outcome{r, e} }()
	timer := time.NewTimer(timeoutDuration(*req.TimeoutMS))
	defer timer.Stop()
	select {
	case result := <-done:
		return result.result, result.err
	case <-timer.C:
		// Preserve the held session until the out-of-band KILL finishes, so its
		// connection ID cannot be reused by another request before cancellation.
		h, release := token.StopAndPinHandle()
		if h != nil {
			_ = p.cancel(context.WithoutCancel(ctx), cfg, *h)
		}
		release()
		cancel()
		<-done
		return model.QueryResult{}, upstream(fmt.Errorf("mysql query timed out"))
	}
}
func (p *poolManager) cancel(ctx context.Context, cfg model.Config, handle model.QueryHandle) error {
	if handle.Kind != model.MysqlConnID {
		return nil
	}
	owner, ok := p.pools.GetReady(cfg.CacheKey())
	if !ok {
		return nil
	}
	lease := owner.pin()
	if lease == nil {
		return nil
	}
	defer lease.Close()
	kill, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// database/sql exposes no atomic try_acquire. A dedicated connection from
	// the cached native options avoids joining a saturated pool's queue. It runs
	// SQLx's connect defaults, without the app's pool-only after_connect hook.
	connector := setupConnector{base: owner.connector, skipApp: true}
	conn, e := connector.Connect(kill)
	if e != nil {
		return nil
	}
	defer conn.Close()
	if exec, ok := conn.(interface {
		ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error)
	}); ok {
		_, _ = exec.ExecContext(kill, fmt.Sprintf("KILL QUERY %d", handle.ID), nil)
	}
	return nil
}
