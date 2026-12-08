package ccusage

import (
	"bytes"
	"encoding/json"
	"fmt"

	"otto/internal/serdejson"
)

type TokenTotals struct {
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func (t *TokenTotals) Add(o TokenTotals) {
	t.InputTokens += o.InputTokens
	t.OutputTokens += o.OutputTokens
	t.CacheReadTokens += o.CacheReadTokens
	t.CacheWriteTokens += o.CacheWriteTokens
	t.TotalTokens += o.TotalTokens
	t.CostUSD += o.CostUSD
}

type DailyModelUsage struct {
	Day              string  `json:"day"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}
type CcusageCheckReq struct {
	Days *uint32 `json:"days"`
}
type CcusageDiffRow struct {
	Provider string      `json:"provider"`
	Model    string      `json:"model"`
	Ours     TokenTotals `json:"ours"`
	Theirs   TokenTotals `json:"theirs"`
}
type CcusageDayRow struct {
	Day    string      `json:"day"`
	Ours   TokenTotals `json:"ours"`
	Theirs TokenTotals `json:"theirs"`
}
type CcusageCheck struct {
	Ran          bool             `json:"ran"`
	Command      string           `json:"command"`
	DurationMS   uint64           `json:"duration_ms"`
	Error        *string          `json:"error"`
	Since        string           `json:"since"`
	Until        string           `json:"until"`
	TotalsOurs   TokenTotals      `json:"totals_ours"`
	TotalsTheirs TokenTotals      `json:"totals_theirs"`
	Rows         []CcusageDiffRow `json:"rows"`
	Daily        []CcusageDayRow  `json:"daily"`
}

func floatField() serdejson.Field {
	return serdejson.Field{Name: "cost_usd", Kind: serdejson.Value, Required: true, Validate: func(raw json.RawMessage) error {
		value := bytes.TrimSpace(raw)
		if len(value) == 0 || !(value[0] == '-' || value[0] >= '0' && value[0] <= '9') {
			return fmt.Errorf("invalid type, expected f64")
		}
		_, err := serdejson.NormalizeNumber(string(value))
		return err
	}}
}
func totalFields() []serdejson.Field {
	fields := []serdejson.Field{}
	for _, name := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "total_tokens"} {
		fields = append(fields, serdejson.Field{Name: name, Kind: serdejson.Uint64, Required: true})
	}
	return append(fields, floatField())
}
func totalsSchema() serdejson.Schema {
	return serdejson.Schema{Name: "TokenTotals", Fields: totalFields()}
}
func stringField(name string) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.String, Required: true}
}
func structField(name string, schema serdejson.Schema) serdejson.Field {
	return serdejson.Field{Name: name, Kind: serdejson.Struct, Required: true, Schema: &schema}
}
func diffSchema() serdejson.Schema {
	return serdejson.Schema{Name: "CcusageDiffRow", Fields: []serdejson.Field{stringField("provider"), stringField("model"), structField("ours", totalsSchema()), structField("theirs", totalsSchema())}}
}
func daySchema() serdejson.Schema {
	return serdejson.Schema{Name: "CcusageDayRow", Fields: []serdejson.Field{stringField("day"), structField("ours", totalsSchema()), structField("theirs", totalsSchema())}}
}
func decodeDTO(raw []byte, schema serdejson.Schema, out any) error {
	fields, err := serdejson.Parse(raw, schema)
	if err != nil {
		return err
	}
	if value, exists := fields["cost_usd"]; exists {
		n, err := serdejson.NormalizeNumber(string(value))
		if err != nil {
			return err
		}
		fields["cost_usd"] = json.RawMessage(n)
	}
	selected, marshalErr := json.Marshal(fields)
	if marshalErr != nil {
		return marshalErr
	}
	return json.Unmarshal(selected, out)
}
func (t *TokenTotals) UnmarshalJSON(raw []byte) error {
	type plain TokenTotals
	var v plain
	if err := decodeDTO(raw, totalsSchema(), &v); err != nil {
		return err
	}
	*t = TokenTotals(v)
	return nil
}
func (r *DailyModelUsage) UnmarshalJSON(raw []byte) error {
	fields := []serdejson.Field{stringField("day"), stringField("provider"), stringField("model")}
	for _, f := range totalFields() {
		if f.Name == "cache_read_tokens" || f.Name == "cache_write_tokens" {
			f.Required = false
			f.Default = true
		}
		fields = append(fields, f)
	}
	type plain DailyModelUsage
	var v plain
	if err := decodeDTO(raw, serdejson.Schema{Name: "DailyModelUsage", Fields: fields}, &v); err != nil {
		return err
	}
	*r = DailyModelUsage(v)
	return nil
}
func (r *CcusageCheckReq) UnmarshalJSON(raw []byte) error {
	type plain CcusageCheckReq
	var v plain
	if err := decodeDTO(raw, serdejson.Schema{Name: "CcusageCheckReq", Fields: []serdejson.Field{{Name: "days", Kind: serdejson.Uint32, Nullable: true, Default: true}}}, &v); err != nil {
		return err
	}
	*r = CcusageCheckReq(v)
	return nil
}
func (r *CcusageDiffRow) UnmarshalJSON(raw []byte) error {
	type plain CcusageDiffRow
	var v plain
	if err := decodeDTO(raw, diffSchema(), &v); err != nil {
		return err
	}
	*r = CcusageDiffRow(v)
	return nil
}
func (r *CcusageDayRow) UnmarshalJSON(raw []byte) error {
	type plain CcusageDayRow
	var v plain
	if err := decodeDTO(raw, daySchema(), &v); err != nil {
		return err
	}
	*r = CcusageDayRow(v)
	return nil
}
func (r *CcusageCheck) UnmarshalJSON(raw []byte) error {
	row, day := diffSchema(), daySchema()
	fields := []serdejson.Field{{Name: "ran", Kind: serdejson.Bool, Required: true}, stringField("command"), {Name: "duration_ms", Kind: serdejson.Uint64, Required: true}, {Name: "error", Kind: serdejson.String, Nullable: true, Default: true}, stringField("since"), stringField("until"), structField("totals_ours", totalsSchema()), structField("totals_theirs", totalsSchema()), {Name: "rows", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &row}}, {Name: "daily", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &day}}}
	type plain CcusageCheck
	var v plain
	if err := decodeDTO(raw, serdejson.Schema{Name: "CcusageCheck", Fields: fields}, &v); err != nil {
		return err
	}
	*r = CcusageCheck(v)
	return nil
}

type sourceFloat float64

func (f sourceFloat) MarshalJSON() ([]byte, error) {
	return serdejson.MarshalFloat64(float64(f)), nil
}
func (t TokenTotals) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{t.InputTokens, t.OutputTokens, t.CacheReadTokens, t.CacheWriteTokens, t.TotalTokens, sourceFloat(t.CostUSD)})
}
func (r DailyModelUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Day              string      `json:"day"`
		Provider         string      `json:"provider"`
		Model            string      `json:"model"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{r.Day, r.Provider, r.Model, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.TotalTokens, sourceFloat(r.CostUSD)})
}
func (r CcusageCheck) MarshalJSON() ([]byte, error) {
	type plain CcusageCheck
	if r.Rows == nil {
		r.Rows = []CcusageDiffRow{}
	}
	if r.Daily == nil {
		r.Daily = []CcusageDayRow{}
	}
	return json.Marshal(plain(r))
}
