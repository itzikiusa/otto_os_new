package mysql

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	native "github.com/go-sql-driver/mysql"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"io"
	"strings"
)

type resultSnapshotter interface{ CurrentResult() native.Result }

func rawRowCost(values []driver.Value, types []string) uint64 {
	return rawRowCostWithLengths(values, types, nil)
}
func rawRowCostWithLengths(values []driver.Value, types []string, lengths []int) uint64 {
	n := uint64(2)
	for i, v := range values {
		cost := uint64(4)
		if v != nil {
			var length uint64
			switch v := v.(type) {
			case []byte:
				length = uint64(len(v))
			case string:
				length = uint64(len(v))
			default:
				length = 8
			}
			if i < len(lengths) && lengths[i] >= 0 {
				length = uint64(lengths[i])
			}
			length = min(length, uint64(model.MaxCellChars))
			typ := types[i]
			switch {
			case strings.Contains(typ, "BLOB") || typ == "BINARY" || typ == "VARBINARY":
				cost = ((length + 2) / 3) * 4
			case typ == "CHAR" || typ == "VARCHAR" || strings.Contains(typ, "TEXT") || typ == "JSON" || typ == "ENUM":
				cost = length
			case typ == "BOOLEAN" || typ == "TINYINT" || typ == "SMALLINT" || typ == "MEDIUMINT" || typ == "INT" || typ == "BIGINT" || strings.HasSuffix(typ, " UNSIGNED") || typ == "FLOAT" || typ == "DOUBLE" || typ == "DECIMAL" || typ == "DATE" || typ == "TIME" || typ == "DATETIME" || typ == "TIMESTAMP":
				cost = max(length, 24)
			default:
				cost = length
			}
		}
		n += 3 + cost
	}
	return n
}
func drainSmallNativeTail(rows driver.Rows) bool {
	for i := 0; i <= model.LeftoverDrainRows; i++ {
		v := make([]driver.Value, len(rows.Columns()))
		e := rows.Next(v)
		if e == io.EOF {
			if sets, ok := rows.(driver.RowsNextResultSet); ok && sets.HasNextResultSet() {
				return false
			}
			return true
		}
		if e != nil {
			return false
		}
	}
	return false
}

// nativeExecute runs one COM_QUERY on the held physical session. A read cap
// stops pulling and retires unread sessions; native commands drain all results
// so CALL/EXECUTE can finish, while retaining every ACK/rowset boundary.
func nativeExecute(ctx context.Context, raw any, statement string, maxRows uint64, bounded, write bool, budget *model.ByteBudget) (model.QueryResult, bool, error) {
	q, ok := raw.(driver.QueryerContext)
	if !ok {
		return model.QueryResult{}, false, errors.New("native MySQL query interface unavailable")
	}
	snapshot, ok := raw.(resultSnapshotter)
	if !ok {
		return model.QueryResult{}, false, errors.New("native MySQL result metadata unavailable")
	}
	completed := map[int]model.QueryResult{}
	unread := false
	rows, executionErr := q.QueryContext(ctx, statement, nil)
	if rows != nil {
		defer func() {
			if unread {
				if conn, ok := raw.(driver.Conn); ok {
					_ = conn.Close()
				}
			}
			_ = rows.Close()
		}()
	}
	if executionErr == nil {
		for {
			names := rows.Columns()
			index := len(snapshot.CurrentResult().AllRowsAffected()) - 1
			if len(names) > 0 {
				current := model.EmptyResult()
				types := make([]string, len(names))
				meta, ok := rows.(interface {
					NativeColumnMetadata(int) (native.NativeColumnMetadata, bool)
				})
				if !ok {
					unread = true
					return model.QueryResult{}, unread, errors.New("native MySQL exact column metadata unavailable")
				}
				exact := make([]native.NativeColumnMetadata, len(names))
				for i, n := range names {
					field, ok := meta.NativeColumnMetadata(i)
					if !ok {
						unread = true
						return model.QueryResult{}, unread, errors.New("native MySQL column metadata index unavailable")
					}
					exact[i] = field
					typ, e := sourceColumnType(field)
					if e != nil {
						unread = true
						return model.QueryResult{}, unread, upstream(e)
					}
					types[i] = typ
					current.Columns = append(current.Columns, resultColumn(n, typ, field))
				}
				finished := false
				for {
					values := make([]driver.Value, len(names))
					e := rows.Next(values)
					if e == io.EOF {
						finished = true
						break
					}
					if e != nil {
						executionErr = e
						break
					}
					if uint64(len(current.Rows)) >= maxRows {
						current.Truncated = true
						if write {
							continue
						}
						finished = true
						unread = !(bounded && drainSmallNativeTail(rows))
						break
					}
					lengths, ok := rows.(interface{ NativeValueLengths() []int })
					if !ok {
						unread = true
						return model.QueryResult{}, unread, errors.New("native MySQL original value lengths unavailable")
					}
					if !budget.Charge(rawRowCostWithLengths(values, types, lengths.NativeValueLengths())) && len(current.Rows) > 0 {
						current.Truncated = true
						r := model.TruncatedBytes
						current.TruncatedReason = &r
						if write {
							continue
						}
						finished = true
						unread = true
						break
					}
					cells := make([]any, len(values))
					for i, v := range values {
						cell, capped := model.CapCellTracked(decodeNativeCell(types[i], v, exact[i]))
						cells[i] = cell
						current.CellsTruncated = current.CellsTruncated || capped
					}
					current.Rows = append(current.Rows, cells)
				}
				if finished {
					current.Stats.RowCount = uint64(len(current.Rows))
					completed[index] = current
				}
				if executionErr != nil || unread || current.Truncated && !write {
					break
				}
			}
			sets, ok := rows.(driver.RowsNextResultSet)
			if !ok || !sets.HasNextResultSet() {
				break
			}
			if e := sets.NextResultSet(); e != nil {
				if e != io.EOF {
					executionErr = e
				}
				break
			}
		}
	}
	counts := snapshot.CurrentResult().AllRowsAffected()
	end := len(counts)
	if executionErr != nil && end > 0 {
		end--
	}
	results := []model.QueryResult{}
	for i := 0; i < end; i++ {
		if r, ok := completed[i]; ok {
			results = append(results, r)
			continue
		}
		r := model.EmptyResult()
		n := uint64(counts[i])
		r.RowsAffected = &n
		if write {
			message := fmt.Sprintf("%d row(s) affected", n)
			r.Message = &message
		}
		results = append(results, r)
	}
	if executionErr != nil {
		if !write || len(results) == 0 {
			return model.QueryResult{}, unread, upstream(executionErr)
		}
		results = append(results, model.ErroredBatchEntry(model.StatementPreview(statement), nativeErrorText(executionErr)))
	}
	return model.FoldBatchResults(results), unread, nil
}
