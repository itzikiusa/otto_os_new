package redis

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func invalid(message string) error { return core.Error{Kind: core.Invalid, Detail: message} }
func upstream(err error) error {
	if err == nil {
		return nil
	}
	var detail core.Error
	if errors.As(err, &detail) {
		return err
	}
	return core.Error{Kind: core.Upstream, Detail: err.Error()}
}
func parseDB(raw string) (int64, bool) {
	n, e := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	return n, e == nil && n >= 0
}
func defaultDB(cfg model.Config) int64 {
	if cfg.Database != nil {
		if n, ok := parseDB(*cfg.Database); ok {
			return n
		}
	}
	return 0
}
func keyspaceFor(cfg model.Config, req model.QueryRequest) (int64, error) {
	scope := req.Scope()
	if scope == nil {
		if raw := strings.TrimSpace(nonempty(cfg.Database)); raw != "" {
			if n, ok := parseDB(raw); ok {
				return n, nil
			}
			return 0, invalid(fmt.Sprintf("redis: '%s' is not a valid non-negative database index", raw))
		}
		return 0, nil
	}
	if db := scope.Keyspace(); db != nil && *db >= 0 {
		return *db, nil
	}
	return 0, invalid(fmt.Sprintf("redis: '%s' is not a keyspace (expected kdb:<n>)", scope.Child()))
}
func shapeReply(v value, maxRows uint64, budget *model.ByteBudget) model.QueryResult {
	v = v.unwrap()
	r := model.EmptyResult()
	if v.kind == '_' {
		r = model.MessageResult("(nil)")
	} else if v.kind == '+' && string(v.text) == "OK" {
		r = model.MessageResult("OK")
	} else if v.kind == '-' || v.kind == '!' {
		r = model.MessageResult("(error) " + serverErrorDisplay(string(v.text)))
	} else if v.kind == '*' || v.kind == '~' || v.kind == '%' {
		r.Columns = []model.Column{model.NewColumn("value")}
		step := 1
		if v.kind == '%' {
			step = 2
			r.Columns = []model.Column{model.NewColumn("key"), model.NewColumn("value")}
		}
		count := len(v.items) / step
		if uint64(count) > maxRows {
			count = int(maxRows)
			r.Truncated = true
		}
		for col := range r.Columns {
			r.Columns[col].Binary = binaryColumn(v.items, col, step, count)
		}
		for i := 0; i < count; i++ {
			row := make([]any, step)
			for col, column := range r.Columns {
				row[col] = columnCell(v.items[i*step+col], column.Binary)
			}
			size := uint64(0)
			for j, cell := range row {
				out, clipped := model.CapCellTracked(cell)
				row[j] = out
				r.CellsTruncated = r.CellsTruncated || clipped
				size += model.ApproxJSONLen(out)
			}
			if !budget.Charge(size) && len(r.Rows) > 0 {
				why := model.TruncatedBytes
				r.TruncatedReason = &why
				r.Truncated = true
				break
			}
			r.Rows = append(r.Rows, row)
		}
		return r
	} else {
		binary := v.kind == '$' && !utf8.Valid(v.text)
		r.Columns = []model.Column{{Name: "value", Binary: binary}}
		r.Rows = [][]any{{valueJSON(v)}}
	}
	for _, row := range r.Rows {
		size := uint64(0)
		for i, cell := range row {
			out, clipped := model.CapCellTracked(cell)
			row[i] = out
			r.CellsTruncated = r.CellsTruncated || clipped
			size += model.ApproxJSONLen(out)
		}
		budget.Charge(size)
	}
	return r
}

// A binary result column needs one non-UTF-8 bulk cell and can only contain
// bulk or null cells. Mixed collections retain their individually typed values.
func binaryColumn(items []value, column, stride, rows int) bool {
	binary := false
	for row := range rows {
		cell := items[row*stride+column].unwrap()
		switch cell.kind {
		case '$':
			binary = binary || !utf8.Valid(cell.text)
		case '_':
			continue
		default:
			return false
		}
	}
	return binary
}

func columnCell(cell value, binary bool) any {
	cell = cell.unwrap()
	if binary && cell.kind == '$' {
		return base64.StdEncoding.EncodeToString(cell.text)
	}
	return valueJSON(cell)
}
