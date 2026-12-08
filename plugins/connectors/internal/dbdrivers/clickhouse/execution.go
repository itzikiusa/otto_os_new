package clickhouse

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/sqlast"
)

type execution struct {
	queries     catalogueQueries
	parser      sqlast.Parser
	connections *connections
}

func singleSelect(sql string) bool {
	count := 0
	for _, word := range strings.FieldsFunc(sql, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_')
	}) {
		if asciiLower(word) == "select" {
			count++
		}
	}
	return count == 1
}
func (e execution) read(ctx context.Context, cfg model.Config, sql string, options queryOptions, maximum uint64, limited bool) (model.QueryResult, error) {
	started := time.Now()
	cap := maximum
	if cap < math.MaxUint64 {
		cap++
	}
	options.Cap = &cap
	options.ServerCap = !limited && singleSelect(sql)
	response, err := e.queries.rows(ctx, cfg, sql, options)
	if err != nil {
		return model.QueryResult{}, err
	}
	result := model.EmptyResult()
	result.Columns = response.Meta
	if result.Columns == nil {
		result.Columns = []model.Column{}
	}
	result.Truncated = uint64(len(response.Data)) > maximum
	result.CellsTruncated = response.CellsTruncated
	if !response.Partial {
		bytes := response.BytesRead
		result.Stats.BytesRead = &bytes
	}
	if response.Prepared {
		if response.TruncatedBytes {
			result.Truncated = true
			reason := model.TruncatedBytes
			result.TruncatedReason = &reason
		}
		result.Rows = response.Data
		if uint64(len(result.Rows)) > maximum {
			result.Rows = result.Rows[:int(maximum)]
		}
		if result.Rows == nil {
			result.Rows = [][]any{}
		}
	} else {
		budget := model.DefaultByteBudget()
		for index, row := range response.Data {
			if uint64(index) >= maximum {
				break
			}
			out := make([]any, len(row))
			var size uint64
			for j, value := range row {
				cell, clipped := model.CapCellTracked(value)
				out[j] = cell
				result.CellsTruncated = result.CellsTruncated || clipped
				size += model.ApproxJSONLen(cell) + 1
			}
			if !budget.Charge(size) && len(result.Rows) > 0 {
				result.Truncated = true
				reason := model.TruncatedBytes
				result.TruncatedReason = &reason
				break
			}
			result.Rows = append(result.Rows, out)
		}
	}
	result.Stats.RowCount = uint64(len(result.Rows))
	result.Stats.DurationMS = uint64(time.Since(started).Milliseconds())
	return result, nil
}
func (e execution) write(ctx context.Context, cfg model.Config, sql string, options queryOptions) (model.QueryResult, error) {
	started := time.Now()
	if _, err := e.queries.text(ctx, cfg, sql, options); err != nil {
		return model.QueryResult{}, err
	}
	result := model.MessageResult("OK")
	result.Stats = model.QueryStats{DurationMS: uint64(time.Since(started).Milliseconds())}
	return result, nil
}
func (e execution) Run(ctx context.Context, cfg model.Config, request model.QueryRequest) (model.QueryResult, error) {
	return e.RunTracked(ctx, cfg, request, &model.CancelToken{})
}
func (e execution) RunTracked(ctx context.Context, cfg model.Config, request model.QueryRequest, token *model.CancelToken) (model.QueryResult, error) {
	text := strings.TrimSpace(request.Statement)
	if text == "" {
		return model.QueryResult{}, invalid("clickhouse: empty statement")
	}
	maximum := uint64(1000)
	if request.MaxRows != nil {
		maximum = *request.MaxRows
	}
	var seconds *uint64
	if request.TimeoutMS != nil && *request.TimeoutMS > 0 {
		value := (*request.TimeoutMS-1)/1000 + 1
		seconds = &value
	}
	options := queryOptions{Database: request.ScopeDatabase(), TimeoutSecs: seconds}
	spans := sqlutil.SplitStatements(text, sqlutil.Clickhouse)
	if len(spans) > 1 {
		return e.batch(ctx, cfg, spans, maximum, options, token)
	}
	statement := text
	if len(spans) > 0 {
		statement = spans[0].Text
	}
	options.ID = uuid.NewString()
	token.Set(model.QueryHandle{Kind: model.ClickhouseQueryID, Text: options.ID})
	class, err := sqlutil.ReadClassWithParser(ctx, e.parser, sqlutil.Clickhouse, statement)
	if err != nil {
		return model.QueryResult{}, err
	}
	if !class.ReturnsRows() {
		return e.write(ctx, cfg, statement, options)
	}
	limit := maximum
	if limit < math.MaxUint64 {
		limit++
	}
	injected, err := sqlutil.InjectRowLimitWithParser(ctx, e.parser, statement, limit, request.Offset)
	if err != nil {
		return model.QueryResult{}, err
	}
	result, err := e.read(ctx, cfg, injected.SQL, options, maximum, injected.Limited)
	if err != nil {
		return model.QueryResult{}, err
	}
	if injected.Limited {
		result.AutoLimited = &maximum
	}
	return result, nil
}
func cloneConfigParams(cfg model.Config) model.Config {
	out := cfg
	out.Params = map[string]json.RawMessage{}
	for key, value := range cfg.Params {
		out.Params[key] = value
	}
	return out
}
func (e execution) batch(ctx context.Context, cfg model.Config, spans []sqlutil.StatementSpan, maximum uint64, options queryOptions, token *model.CancelToken) (model.QueryResult, error) {
	batch := cloneConfigParams(cfg)
	if options.Database != nil {
		batch.Database = options.Database
	}
	batch.Params["__ch_session"], _ = json.Marshal(uuid.NewString())
	batch.Params["__ch_session_continued"] = json.RawMessage("false")
	initialKey := batch.CacheKey()
	defer func() {
		if e.connections != nil {
			e.connections.close(initialKey)
			e.connections.close(batch.CacheKey())
		}
	}()
	results := []model.QueryResult{}
	http := transportFor(batch) == transportHTTP
	var httpPoolKey string
	if http {
		// The HTTP transport and its server feature probe belong to the profile.
		// The batch's unique session and read-only negotiation remain separate.
		httpPoolKey = cfg.CacheKey()
	}
	for index, span := range spans {
		if http {
			batch.Params["__ch_session_continued"] = json.RawMessage("false")
			if index > 0 {
				batch.Params["__ch_session_continued"] = json.RawMessage("true")
			}
		}
		current := queryOptions{ID: uuid.NewString(), TimeoutSecs: options.TimeoutSecs, httpPoolKey: httpPoolKey}
		token.Set(model.QueryHandle{Kind: model.ClickhouseQueryID, Text: current.ID})
		class, err := sqlutil.ReadClassWithParser(ctx, e.parser, sqlutil.Clickhouse, span.Text)
		var result model.QueryResult
		if err == nil {
			if class.ReturnsRows() {
				result, err = e.read(ctx, batch, span.Text, current, maximum, false)
			} else {
				result, err = e.write(ctx, batch, span.Text, current)
			}
			if http {
				// Cancelling the client request can win the race with the
				// server's KILL reply. Keep the native batch error and omit
				// the transport URL, which contains the query and session IDs.
				if errors.Is(err, context.Canceled) {
					err = errors.New("Code: 394. DB::Exception: Query was cancelled. (QUERY_WAS_CANCELLED)")
				}
				err = upstream(err)
			}
		}
		preview := model.StatementPreview(span.Text)
		if err != nil {
			results = append(results, model.ErroredBatchEntry(preview, err.Error()))
			break
		}
		result.Statement = &preview
		results = append(results, result)
	}
	return model.FoldBatchResults(results), nil
}
func (e execution) Cancel(ctx context.Context, cfg model.Config, handle model.QueryHandle) error {
	if handle.Kind != model.ClickhouseQueryID {
		return nil
	}
	if transportFor(cfg) == transportNative {
		return e.connections.killNative(cfg, handle.Text)
	}
	client, ready := e.connections.http.GetReady(cfg.CacheKey())
	if !ready {
		// A batch pools its HTTP sessions under separate keys. Send the
		// cancel outside that session even if the base profile is cold.
		var err error
		client, err = buildHTTPClient(cfg)
		if err != nil {
			return err
		}
		defer client.CloseIdleConnections()
	}
	conn, err := newHTTPConnection(cfg, client, e.parser, httpOptions{})
	if err != nil {
		return err
	}
	_, _ = conn.queryRaw(ctx, "KILL QUERY WHERE query_id = '"+escape(handle.Text)+"'")
	return nil
}
