package clickhouse

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	dbformat "github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/format"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/sqlutil"
	"github.com/itzikiusa/otto-plugin-connectors/internal/serdejson"
	"strings"
)

const httpResponseByteCap = 128 * 1024 * 1024
const offRuntimeParseBytes = 1024 * 1024
const streamParseChunkBytes = 256 * 1024

type rawRows struct {
	Meta                                              []model.Column
	Data                                              [][]any
	BytesRead                                         uint64
	Prepared, TruncatedBytes, CellsTruncated, Partial bool
}

func emptyRawRows() rawRows { return rawRows{Meta: []model.Column{}, Data: [][]any{}} }

var metaSchema = serdejson.Schema{Name: "MetaCol", Fields: []serdejson.Field{{Name: "name", Kind: serdejson.String, Required: true}, {Name: "type", Kind: serdejson.String, Required: true}}}

func unsignedJSON(raw json.RawMessage) error {
	var number uint64
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("invalid type: null, expected u64")
	}
	return json.Unmarshal(raw, &number)
}

var statisticsSchema = serdejson.Schema{Name: "Statistics", Fields: []serdejson.Field{{Name: "bytes_read", Kind: serdejson.Value, Default: true, Validate: unsignedJSON}}}
var replySchema = serdejson.Schema{Name: "JsonResponse", Fields: []serdejson.Field{
	{Name: "meta", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &metaSchema}},
	{Name: "data", Kind: serdejson.Array, Default: true, Element: &serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Value}}},
	{Name: "statistics", Kind: serdejson.Struct, Default: true, Schema: &statisticsSchema},
	{Name: "exception", Kind: serdejson.String, Nullable: true},
}}

func losslessValue(decoder *json.Decoder) (any, error) {
	token, e := decoder.Token()
	if e != nil {
		return nil, e
	}
	switch value := token.(type) {
	case json.Number:
		return serdejson.NormalizeNumber(string(value))
	case json.Delim:
		switch value {
		case '[':
			values := []any{}
			for decoder.More() {
				v, e := losslessValue(decoder)
				if e != nil {
					return nil, e
				}
				values = append(values, v)
			}
			_, e = decoder.Token()
			return values, e
		case '{':
			pairs := []any{}
			object := map[string]any{}
			duplicate := false
			for decoder.More() {
				k, e := decoder.Token()
				if e != nil {
					return nil, e
				}
				name, ok := k.(string)
				if !ok {
					return nil, fmt.Errorf("JSON object key is not a string")
				}
				v, e := losslessValue(decoder)
				if e != nil {
					return nil, e
				}
				if _, ok = object[name]; ok {
					duplicate = true
				}
				object[name] = v
				pairs = append(pairs, []any{name, v})
			}
			if _, e = decoder.Token(); e != nil {
				return nil, e
			}
			if duplicate {
				return pairs, nil
			}
			return object, nil
		}
		return nil, fmt.Errorf("unexpected JSON delimiter")
	default:
		return value, nil
	}
}
func losslessRow(raw []byte) ([]any, error) {
	if _, e := serdejson.ParseValue(raw); e != nil {
		return nil, e
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	v, e := losslessValue(decoder)
	if e != nil {
		return nil, e
	}
	row, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("expected result row array")
	}
	if _, e = decoder.Token(); e != io.EOF {
		if e == nil {
			e = fmt.Errorf("trailing JSON value")
		}
		return nil, e
	}
	return row, nil
}
func parseReply(text string) (rawRows, *string, error) {
	raw := emptyRawRows()
	fields, e := serdejson.Parse([]byte(text), replySchema)
	if e != nil {
		return raw, nil, e
	}
	if field := fields["meta"]; len(field) > 0 {
		var metas []json.RawMessage
		if e := json.Unmarshal(field, &metas); e != nil {
			return raw, nil, e
		}
		for _, meta := range metas {
			values, e := serdejson.Parse(meta, metaSchema)
			if e != nil {
				return raw, nil, e
			}
			var name, ty string
			if e := json.Unmarshal(values["name"], &name); e != nil {
				return raw, nil, e
			}
			if e := json.Unmarshal(values["type"], &ty); e != nil {
				return raw, nil, e
			}
			raw.Meta = append(raw.Meta, model.Column{Name: name, TypeHint: &ty})
		}
	}
	if field := fields["data"]; len(field) > 0 {
		var rows []json.RawMessage
		if e := json.Unmarshal(field, &rows); e != nil {
			return raw, nil, e
		}
		for _, bytes := range rows {
			row, e := losslessRow(bytes)
			if e != nil {
				return raw, nil, e
			}
			raw.Data = append(raw.Data, row)
		}
	}
	if field := fields["statistics"]; len(field) > 0 {
		values, e := serdejson.Parse(field, statisticsSchema)
		if e != nil {
			return raw, nil, e
		}
		if bytes := values["bytes_read"]; len(bytes) > 0 {
			if e := json.Unmarshal(bytes, &raw.BytesRead); e != nil {
				return raw, nil, e
			}
		}
	}
	var exception *string
	if bytes := fields["exception"]; len(bytes) > 0 {
		if e := json.Unmarshal(bytes, &exception); e != nil {
			return raw, nil, e
		}
	}
	return raw, exception, nil
}
func decodeJSONReply(text string) (rawRows, error) {
	raw, exception, e := parseReply(text)
	if e != nil {
		if message, ok := dbformat.CHTrailingException(text); ok {
			return emptyRawRows(), fmt.Errorf("%s", dbformat.CHMidstreamMessage(message, nil))
		}
		return emptyRawRows(), e
	}
	if exception != nil {
		rows := uint64(len(raw.Data))
		return emptyRawRows(), fmt.Errorf("%s", dbformat.CHMidstreamMessage(*exception, &rows))
	}
	return raw, nil
}

type streamPhase uint8

const (
	phaseHead streamPhase = iota
	phaseData
	phaseTail
	phaseWhole
)

type compactStream struct {
	phase                                   streamPhase
	text                                    strings.Builder
	meta                                    []model.Column
	rows                                    [][]any
	rowCap                                  *uint64
	budget                                  *model.ByteBudget
	truncatedBytes, cellsTruncated, stopped bool
}

func newCompactStream(cap *uint64) *compactStream {
	return &compactStream{meta: []model.Column{}, rows: [][]any{}, rowCap: cap, budget: model.DefaultByteBudget()}
}
func (s *compactStream) Buffered() int { return s.text.Len() }
func (s *compactStream) PushLine(line string) error {
	switch s.phase {
	case phaseHead:
		s.text.WriteString(line)
		s.text.WriteByte('\n')
		if strings.TrimSpace(line) == `"data":` {
			head, _, e := parseReply(s.text.String() + "[]}")
			if e != nil {
				s.phase = phaseWhole
			} else {
				s.meta = head.Meta
				s.text.Reset()
				s.phase = phaseData
			}
		} else if s.text.Len() > offRuntimeParseBytes {
			s.phase = phaseWhole
		}
	case phaseData:
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "[" {
			return nil
		}
		if trimmed == "]" || trimmed == "]," {
			s.phase = phaseTail
			return nil
		}
		if s.stopped {
			return nil
		}
		row, e := losslessRow([]byte(strings.TrimSuffix(trimmed, ",")))
		if e != nil {
			if message, ok := dbformat.CHTrailingException(line); ok {
				rows := uint64(len(s.rows))
				return fmt.Errorf("%s", dbformat.CHMidstreamMessage(message, &rows))
			}
			return fmt.Errorf("clickhouse: undecodable result row: %w", e)
		}
		s.accept(row)
	case phaseTail, phaseWhole:
		s.text.WriteString(line)
		s.text.WriteByte('\n')
	}
	return nil
}
func (s *compactStream) accept(row []any) {
	size := uint64(0)
	for i, value := range row {
		var clipped bool
		row[i], clipped = model.CapCellTracked(value)
		s.cellsTruncated = s.cellsTruncated || clipped
		size += model.ApproxJSONLen(row[i]) + 1
	}
	if !s.budget.Charge(size) && len(s.rows) > 0 {
		s.truncatedBytes = true
		s.stopped = true
		return
	}
	s.rows = append(s.rows, row)
	if s.rowCap != nil && uint64(len(s.rows)) >= *s.rowCap {
		s.stopped = true
	}
}
func (s *compactStream) PushLines(data []byte) error {
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		text := sqlutil.LossyUTF8(line)
		if e := s.PushLine(strings.TrimSuffix(text, "\r")); e != nil {
			return e
		}
	}
	return nil
}
func (s *compactStream) Finish() (rawRows, error) {
	prepared := rawRows{Meta: s.meta, Data: s.rows, Prepared: true, TruncatedBytes: s.truncatedBytes, CellsTruncated: s.cellsTruncated}
	if s.stopped && s.phase != phaseTail {
		prepared.Partial = true
		return prepared, nil
	}
	switch s.phase {
	case phaseHead, phaseWhole:
		return decodeJSONReply(s.text.String())
	case phaseData:
		if message, ok := dbformat.CHTrailingException(s.text.String()); ok {
			rows := uint64(len(s.rows))
			return emptyRawRows(), fmt.Errorf("%s", dbformat.CHMidstreamMessage(message, &rows))
		}
		return emptyRawRows(), fmt.Errorf("clickhouse: reply ended inside the result rows")
	case phaseTail:
		tail, exception, e := parseReply("{" + s.text.String())
		if e == nil {
			if exception != nil {
				rows := uint64(len(s.rows))
				return emptyRawRows(), fmt.Errorf("%s", dbformat.CHMidstreamMessage(*exception, &rows))
			}
			prepared.BytesRead = tail.BytesRead
		} else if message, ok := dbformat.CHTrailingException(s.text.String()); ok {
			rows := uint64(len(s.rows))
			return emptyRawRows(), fmt.Errorf("%s", dbformat.CHMidstreamMessage(message, &rows))
		}
		return prepared, nil
	}
	return emptyRawRows(), fmt.Errorf("clickhouse: invalid compact reader phase")
}
