package mysql

import (
	"context"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
	"math"
	"strings"
	"time"
)

func probeLimit(n uint64) uint64 {
	if n == math.MaxUint64 {
		return n
	}
	return n + 1
}

func (s *scopedSession) executeStatement(ctx context.Context, raw any, statement string, maxRows uint64, bounded, write bool, budget *model.ByteBudget) (model.QueryResult, bool, error) {
	if !s.token.AdmitStatement() {
		return model.QueryResult{}, false, context.Canceled
	}
	return nativeExecute(ctx, raw, statement, maxRows, bounded, write, budget)
}

// runScript retains one native session and asks its current SQL mode before
// scanning each next statement. SET, CALL and EXECUTE may alter that mode.
func runScript(ctx context.Context, parser sqlast.Parser, lease *poolLease, text string, req model.QueryRequest, maxRows uint64, activeDB *string, token *model.CancelToken, retire, localFiles bool) (model.QueryResult, error) {
	session, e := acquireScoped(ctx, lease, activeDB, token)
	if e != nil {
		return model.QueryResult{}, e
	}
	session.Retire = retire
	defer session.Close()
	scanner := sqlutil.NewScanner(text, sqlutil.Mysql)
	results := []model.QueryResult{}
	budget := model.DefaultByteBudget()
	var answer model.QueryResult
	e = session.Conn.Raw(func(raw any) error {
		mode, ok := raw.(interface{ NoBackslashEscapes() bool })
		if !ok {
			return invalid("native MySQL lexical mode unavailable")
		}
		first, exists := scanner.Next(mode.NoBackslashEscapes())
		batch := scanner.HasMore(mode.NoBackslashEscapes())
		statement := text
		if exists {
			statement = first.Text
		}
		for {
			if sqlutil.LeavesSessionState(statement) {
				session.Retire = true
			}
			started := time.Now()
			var result model.QueryResult
			var auto *uint64
			route, err := sqlutil.ReadClassWithParser(ctx, parser, sqlutil.Mysql, statement)
			if err == nil {
				if route.ReturnsRows() {
					var offset *uint64
					if !batch {
						offset = req.Offset
					}
					limited, limitErr := sqlutil.InjectRowLimitWithParser(ctx, parser, statement, probeLimit(maxRows), offset)
					err = limitErr
					if err == nil {
						if limited.Limited {
							n := maxRows
							auto = &n
						}
						var unread bool
						result, unread, err = session.executeStatement(ctx, raw, limited.SQL, maxRows, limited.Limited, false, budget)
						session.Retire = session.Retire || unread
					}
				} else {
					err = authorizeLocalInfile(ctx, parser, raw, statement, localFiles)
					if err == nil {
						result, _, err = session.executeStatement(ctx, raw, statement, maxRows, false, true, budget)
					}
				}
			}
			if err != nil {
				if !batch {
					return err
				}
				results = append(results, model.ErroredBatchEntry(model.StatementPreview(statement), err.Error()))
				break
			}
			result.Stats.DurationMS = uint64(time.Since(started) / time.Millisecond)
			result.Stats.RowCount = uint64(len(result.Rows))
			if !batch {
				result.AutoLimited = auto
				answer = result
				return nil
			}
			preview := model.StatementPreview(statement)
			result.Statement = &preview
			trailing := result.MoreResults
			result.MoreResults = nil
			failed := result.Errored
			results = append(results, result)
			for _, r := range trailing {
				r.Statement = &preview
				failed = failed || r.Errored
				results = append(results, r)
			}
			if failed {
				break
			}
			next, ok := scanner.Next(mode.NoBackslashEscapes())
			if !ok {
				break
			}
			statement = next.Text
		}
		answer = model.FoldBatchResults(results)
		return nil
	})
	if e != nil {
		return model.QueryResult{}, upstream(e)
	}
	return answer, nil
}

func governedRead(ctx context.Context, parser sqlast.Parser, lease *poolLease, cfg model.Config, req model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	spans := sqlutil.SplitStatements(strings.TrimSpace(req.Statement), sqlutil.Mysql)
	if len(spans) == 0 {
		return model.QueryResult{}, invalid("empty statement")
	}
	session, e := acquireScoped(ctx, lease, effectiveDB(req.ScopeDatabase(), cfg), token)
	if e != nil {
		return model.QueryResult{}, e
	}
	session.Retire = req.TimeoutMS != nil && *req.TimeoutMS > 0
	for _, span := range spans {
		session.Retire = session.Retire || sqlutil.LeavesSessionState(span.Text)
	}
	defer session.Close()
	if _, e = session.Conn.ExecContext(ctx, "START TRANSACTION READ ONLY"); e != nil {
		return model.QueryResult{}, upstream(e)
	}
	rolled := false
	unread := false
	defer func() {
		if !rolled && !unread {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if _, err := session.Conn.ExecContext(cleanup, "ROLLBACK"); err != nil {
				session.Retire = true
			}
		}
	}()
	maxRows := uint64(1000)
	if req.MaxRows != nil {
		maxRows = *req.MaxRows
	}
	results := []model.QueryResult{}
	budget := model.DefaultByteBudget()
	single := len(spans) == 1
	for _, span := range spans {
		started := time.Now()
		var offset *uint64
		if single {
			offset = req.Offset
		}
		limited, err := sqlutil.InjectRowLimitWithParser(ctx, parser, span.Text, probeLimit(maxRows), offset)
		result := model.QueryResult{}
		if err == nil {
			err = session.Conn.Raw(func(raw any) error {
				var pending bool
				var executeErr error
				result, pending, executeErr = session.executeStatement(ctx, raw, limited.SQL, maxRows, limited.Limited, false, budget)
				unread = unread || pending
				return executeErr
			})
		}
		if err != nil {
			if single {
				return model.QueryResult{}, upstream(err)
			}
			results = append(results, model.ErroredBatchEntry(model.StatementPreview(span.Text), upstream(err).Error()))
			break
		}
		result.Stats.DurationMS = uint64(time.Since(started) / time.Millisecond)
		result.Stats.RowCount = uint64(len(result.Rows))
		if single {
			if limited.Limited {
				n := maxRows
				result.AutoLimited = &n
			}
		} else {
			preview := model.StatementPreview(span.Text)
			result.Statement = &preview
		}
		results = append(results, result)
	}
	if unread {
		session.Retire = true
	} else {
		if _, e = session.Conn.ExecContext(ctx, "ROLLBACK"); e != nil {
			return model.QueryResult{}, upstream(e)
		}
		rolled = true
	}
	return model.FoldBatchResults(results), nil
}
