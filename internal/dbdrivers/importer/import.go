// Package importer ports file parsing and engine-aware INSERT generation.
// It performs no IO/execution/authorization; callers retain file and write gates.
package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Format string

const (
	CSV              Format = "csv"
	TSV              Format = "tsv"
	JSON             Format = "json"
	NDJSON           Format = "ndjson"
	MaxExpandedCells        = 2_000_000
)

type Table struct {
	Columns []string
	Rows    [][]any
}
type Flavor uint8

const (
	Mysql Flavor = iota
	Clickhouse
	Postgres
)

func decodeJSON(b []byte) (any, error) {
	value, err := orderedjson.Decode(b)
	if diagnostic, ok := err.(*serdejson.Error); ok {
		return nil, fmt.Errorf("%s", diagnostic.Plain())
	}
	return value, err
}
// ParseRows retains the original source numeric materialization for all callers.
func ParseRows(format Format, b []byte) (Table, error) {
	return parseRows(format, b, decodeJSON)
}

// ParseClickHouseRows preserves numeric token text for typed Decimal assignment.
// It changes neither the default parser nor the existing validation/import gates.
func ParseClickHouseRows(format Format, b []byte) (Table, error) {
	return parseRows(format, b, func(raw []byte) (any, error) {
		value, err := orderedjson.DecodeExactNumbers(raw)
		if diagnostic, ok := err.(*serdejson.Error); ok {
			return nil, fmt.Errorf("%s", diagnostic.Plain())
		}
		return value, err
	})
}

func parseRows(format Format, b []byte, decode func([]byte) (any, error)) (Table, error) {
	if len(bytes.Trim(b, " \t\n\r\x0b\x0c")) == 0 {
		return Table{}, fmt.Errorf("import file is empty")
	}
	if format != JSON && !utf8.Valid(b) {
		return Table{}, fmt.Errorf("import file is not valid UTF-8")
	}
	switch format {
	case CSV:
		return parseDelimited(string(b), ',')
	case TSV:
		return parseDelimited(string(b), '\t')
	case JSON:
		v, e := decode(b)
		if e != nil {
			return Table{}, fmt.Errorf("invalid JSON: %w", e)
		}
		arr, ok := v.([]any)
		if !ok {
			return Table{}, fmt.Errorf("JSON import must be an array of objects")
		}
		return parseObjects(arr)
	case NDJSON:
		arr := []any{}
		lines := strings.Split(string(b), "\n")
		for index, line := range lines {
			// Rust str::lines removes CR only from a CRLF terminator.
			if index < len(lines)-1 {
				line = strings.TrimSuffix(line, "\r")
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			v, e := decode([]byte(line))
			if e != nil {
				return Table{}, fmt.Errorf("invalid NDJSON: %w", e)
			}
			arr = append(arr, v)
		}
		return parseObjects(arr)
	default:
		return Table{}, fmt.Errorf("unsupported import format %q", format)
	}
}
func parseObjects(objects []any) (Table, error) {
	columns := []string{}
	seen := map[string]bool{}
	maps := make([]*orderedjson.Object, 0, len(objects))
	for _, v := range objects {
		m, ok := v.(*orderedjson.Object)
		if !ok {
			return Table{}, fmt.Errorf("every import record must be a JSON object")
		}
		var expansion error
		m.Range(func(k string, _ any) bool {
			if !seen[k] {
				seen[k] = true
				columns = append(columns, k)
				if len(objects) > MaxExpandedCells/len(columns) {
					expansion = fmt.Errorf("JSON import exceeds %d expanded cells (rows × union of fields); split the file into smaller batches or use fewer fields", MaxExpandedCells)
					return false
				}
			}
			return true
		})
		if expansion != nil {
			return Table{}, expansion
		}
		maps = append(maps, m)
	}
	if len(columns) == 0 {
		return Table{}, fmt.Errorf("import file has no columns")
	}
	rows := make([][]any, 0, len(maps))
	for _, m := range maps {
		row := make([]any, len(columns))
		for i, c := range columns {
			row[i], _ = m.Get(c)
		}
		rows = append(rows, row)
	}
	return Table{columns, rows}, nil
}
func parseDelimited(text string, delimiter rune) (Table, error) {
	records := [][]string{}
	record := []string{}
	var field strings.Builder
	quoted := false
	r := []rune(text)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '"' && quoted:
			if i+1 < len(r) && r[i+1] == '"' {
				field.WriteRune('"')
				i++
			} else {
				quoted = false
			}
		case c == '"':
			quoted = true
		case c == delimiter && !quoted:
			record = append(record, field.String())
			field.Reset()
		case c == '\n' && !quoted:
			record = append(record, field.String())
			field.Reset()
			records = append(records, record)
			record = []string{}
		case c == '\r' && !quoted:
		default:
			field.WriteRune(c)
		}
	}
	// Source permits unfinished quotes and ignores completely blank records.
	if field.Len() > 0 || len(record) > 0 {
		record = append(record, field.String())
		records = append(records, record)
	}
	filtered := records[:0]
	for _, r := range records {
		if len(r) != 1 || r[0] != "" {
			filtered = append(filtered, r)
		}
	}
	if len(filtered) == 0 {
		return Table{}, fmt.Errorf("delimited file has no header row")
	}
	columns := filtered[0]
	rows := make([][]any, 0, len(filtered)-1)
	for i, r := range filtered[1:] {
		if len(r) != len(columns) {
			return Table{}, fmt.Errorf("row %d has %d field(s) but the header has %d column(s)", i+2, len(r), len(columns))
		}
		row := make([]any, len(r))
		for i, v := range r {
			row[i] = v
		}
		rows = append(rows, row)
	}
	return Table{columns, rows}, nil
}
func compact(v any) (string, error) {
	raw, err := orderedjson.Marshal(v)
	return string(raw), err
}
func (f Flavor) Ident(s string) string {
	if f == Postgres {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	if f == Clickhouse {
		s = strings.ReplaceAll(s, `\`, `\\`)
	}
	return "`" + strings.ReplaceAll(s, "`", "``") + "`"
}
func SQLLiteral(v any, f Flavor) (string, error) {
	quote := func(s string) string {
		if f == Mysql || f == Clickhouse {
			s = strings.ReplaceAll(s, `\`, `\\`)
		}
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	switch v := v.(type) {
	case nil:
		return "NULL", nil
	case bool:
		if v {
			return "TRUE", nil
		}
		return "FALSE", nil
	case string:
		return quote(v), nil
	case orderedjson.ExactNumber:
		if f != Clickhouse {
			return "", fmt.Errorf("exact numeric tokens require ClickHouse import")
		}
		raw, e := v.MarshalJSON()
		return string(raw), e
	case json.Number:
		s, e := compact(v)
		return s, e
	default:
		s, e := compact(v)
		if e != nil {
			return "", e
		}
		switch v.(type) {
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
			return s, nil
		}
		return quote(s), nil
	}
}
func CoerceScalar(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	if strings.EqualFold(trimmed, "true") {
		return true
	}
	if strings.EqualFold(trimmed, "false") {
		return false
	}
	if n, e := strconv.ParseInt(trimmed, 10, 64); e == nil {
		return json.Number(strconv.FormatInt(n, 10))
	}
	if n, e := strconv.ParseFloat(trimmed, 64); e == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
		return json.Number(strconv.FormatFloat(n, 'g', -1, 64))
	}
	return s
}
func BuildInsertBatch(table string, columns []string, rows [][]any, f Flavor) (string, error) {
	cols := make([]string, len(columns))
	for i, c := range columns {
		cols[i] = f.Ident(c)
	}
	values := make([]string, 0, len(rows))
	for _, row := range rows {
		cells := make([]string, len(columns))
		for i := range columns {
			var v any
			if i < len(row) {
				v = row[i]
			}
			s, e := SQLLiteral(v, f)
			if e != nil {
				return "", e
			}
			cells[i] = s
		}
		values = append(values, "("+strings.Join(cells, ", ")+")")
	}
	return "INSERT INTO " + f.Ident(table) + " (" + strings.Join(cols, ", ") + ") VALUES " + strings.Join(values, ", "), nil
}
func BuildInsertStatements(table string, columns []string, rows [][]any, batchSize int, f Flavor) ([]string, error) {
	out := []string{}
	if len(columns) == 0 || len(rows) == 0 {
		return out, nil
	}
	if batchSize < 1 {
		batchSize = 1
	}
	for len(rows) > 0 {
		n := min(batchSize, len(rows))
		s, e := BuildInsertBatch(table, columns, rows[:n], f)
		if e != nil {
			return nil, e
		}
		out = append(out, s)
		rows = rows[n:]
	}
	return out, nil
}
