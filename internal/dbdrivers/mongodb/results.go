package mongodb

import (
	"bytes"
	"encoding/json"
	"go.mongodb.org/mongo-driver/v2/bson"
	"otto/internal/dbdrivers/model"
	"otto/internal/orderedjson"
	"time"
)

const maxDocColumns = 500
const maxResultCells = 1000000

func encodedJSONLen(value any) uint64 {
	var counter countingWriter
	encoder := json.NewEncoder(&counter)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return ^uint64(0)
	}
	return counter.n - 1
}

type countingWriter struct{ n uint64 }

func (c *countingWriter) Write(data []byte) (int, error) {
	c.n += uint64(len(data))
	return len(data), nil
}
func capTypedCell(value any) (any, bool) {
	switch v := value.(type) {
	case *orderedjson.Object:
		if v == nil {
			return (*orderedjson.Object)(nil), false
		}
		result := orderedjson.New()
		clipped := false
		v.Range(func(key string, val any) bool {
			item, c := capTypedCell(val)
			clipped = clipped || c
			result.Set(key, item)
			return true
		})
		return result, clipped
	case map[string]any:
		result := make(map[string]any, len(v))
		clipped := false
		for key, val := range v {
			var c bool
			result[key], c = capTypedCell(val)
			clipped = clipped || c
		}
		return result, clipped
	case jsonObject:
		result := make(jsonObject, 0, len(v))
		clipped := false
		for _, field := range v {
			item, c := capTypedCell(field.Value)
			clipped = clipped || c
			result = append(result, jsonField{field.Key, item})
		}
		return result, clipped
	case []any:
		result := make([]any, len(v))
		clipped := false
		for i, item := range v {
			var c bool
			result[i], c = capTypedCell(item)
			clipped = clipped || c
		}
		return result, clipped
	default:
		return model.CapCellTracked(value)
	}
}
func docValue(doc bson.D, key string) (any, bool) {
	for _, entry := range doc {
		if entry.Key == key {
			return entry.Value, true
		}
	}
	return nil, false
}
func docsToResult(docs []bson.D, truncated bool, started time.Time) model.QueryResult {
	seen := map[string]bool{}
	columns := []string{}
	for _, doc := range docs {
		if _, ok := docValue(doc, "_id"); ok {
			columns = append(columns, "_id")
			seen["_id"] = true
			break
		}
	}
	spilled := false
union:
	for _, doc := range docs {
		for _, entry := range doc {
			if seen[entry.Key] {
				continue
			}
			if len(columns) >= maxDocColumns {
				spilled = true
				break union
			}
			seen[entry.Key] = true
			columns = append(columns, entry.Key)
		}
	}
	if !spilled {
		for _, doc := range docs {
			for _, entry := range doc {
				if !seen[entry.Key] {
					spilled = true
				}
			}
		}
	}
	width := len(columns)
	result := model.EmptyResult()
	for _, name := range columns {
		result.Columns = append(result.Columns, model.NewColumn(name))
	}
	if spilled {
		width++
		result.Columns = append(result.Columns, model.NewColumn("$other"))
	}
	budget := model.DefaultByteBudget()
	byteTruncated := !budget.Charge(1024 + encodedJSONLen(result.Columns))
	if byteTruncated {
		result.Columns = []model.Column{}
	}
rows:
	for _, doc := range docs {
		if byteTruncated || (len(result.Rows)+1)*width > maxResultCells {
			byteTruncated = true
			break
		}
		if !budget.Charge(3) {
			byteTruncated = true
			break
		}
		row := make([]any, 0, width)
		for _, name := range columns {
			var value any
			if raw, ok := docValue(doc, name); ok {
				var clipped bool
				value, clipped = capTypedCell(bsonToJSONTyped(raw))
				result.CellsTruncated = result.CellsTruncated || clipped
			}
			if !budget.Charge(encodedJSONLen(value) + 1) {
				byteTruncated = true
				break rows
			}
			row = append(row, value)
		}
		if spilled {
			rest := orderedjson.New()
			for _, entry := range doc {
				if !seen[entry.Key] {
					rest.Set(entry.Key, bsonToJSONTyped(entry.Value))
				}
			}
			var value any
			if rest.Len() > 0 {
				var clipped bool
				value, clipped = capTypedCell(rest)
				result.CellsTruncated = result.CellsTruncated || clipped
			}
			if !budget.Charge(encodedJSONLen(value) + 1) {
				byteTruncated = true
				break
			}
			row = append(row, value)
		}
		result.Rows = append(result.Rows, row)
	}
	result.Stats = model.QueryStats{DurationMS: uint64(time.Since(started) / time.Millisecond), RowCount: uint64(len(result.Rows))}
	result.Truncated = truncated || byteTruncated
	if byteTruncated {
		reason := model.TruncatedBytes
		result.TruncatedReason = &reason
	}
	return result
}
func approxDocLen(doc bson.D) uint64 {
	n := uint64(2)
	for _, entry := range doc {
		n += uint64(len(entry.Key)+4) + approxBSONLen(entry.Value)
	}
	return n
}
func approxBSONLen(value any) uint64 {
	switch v := value.(type) {
	case string:
		return uint64(len(v) + 2)
	case bson.D:
		return approxDocLen(v)
	case bson.A:
		n := uint64(2)
		for _, item := range v {
			n += approxBSONLen(item) + 1
		}
		return n
	case bson.Binary:
		return uint64(len(v.Data)*4/3 + 40)
	case nil, bson.Undefined:
		return 4
	case bool:
		return 5
	default:
		return 24
	}
}
func distinctToResult(values []any, maxRows uint64, started time.Time) model.QueryResult {
	docs := make([]bson.D, 0, min(uint64(len(values)), maxRows))
	for i, value := range values {
		if uint64(i) >= maxRows {
			break
		}
		docs = append(docs, bson.D{{Key: "value", Value: value}})
	}
	result := docsToResult(docs, uint64(len(values)) > maxRows, started)
	if len(result.Columns) == 0 {
		result.Columns = []model.Column{model.NewColumn("value")}
	}
	if result.Truncated {
		message := "Distinct values were capped for display. Increase the row limit or use an aggregation for large results; Export all rows supports find/aggregate only."
		result.Message = &message
	}
	return result
}
func rawJSON(value any) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), err
}
