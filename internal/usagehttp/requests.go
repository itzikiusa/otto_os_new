package usagehttp

import (
	"encoding/json"
	"net/http"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"otto/internal/usage/budget"
	"strconv"
	"strings"
)

var configSchema = httpjson.Schema{Name: "UsageConfigReq", Fields: []httpjson.Field{{Name: "enabled", Kind: httpjson.Bool, Nullable: true}, {Name: "retention_days", Kind: serdejson.Uint32, Nullable: true}, {Name: "metrics_interval_secs", Kind: serdejson.Uint64, Nullable: true}, {Name: "clickhouse_path", Kind: httpjson.String, Nullable: true}}}
var forecastSchema = httpjson.Schema{Name: "ForecastReq", Fields: []httpjson.Field{{Name: "feature", Kind: httpjson.String, Required: true}, {Name: "provider", Kind: httpjson.String, Required: true}, {Name: "est_tokens", Kind: serdejson.Uint64, Nullable: true}}}
var ccSchema = httpjson.Schema{Name: "CcusageCheckReq", Fields: []httpjson.Field{{Name: "days", Kind: serdejson.Uint32, Nullable: true}}}
var ingestSchema = httpjson.Schema{Name: "IngestUsageReq", Fields: []httpjson.Field{{Name: "model", Kind: httpjson.String, Default: true}, {Name: "kind", Kind: httpjson.String, Default: true}, {Name: "input_tokens", Kind: serdejson.Uint64, Default: true}, {Name: "output_tokens", Kind: serdejson.Uint64, Default: true}, {Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true}, {Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true}, {Name: "cost_usd", Kind: serdejson.Float64, Default: true}, {Name: "duration_ms", Kind: serdejson.Uint64, Default: true}}}
var wsBudgetSchema = httpjson.Schema{Name: "WorkspaceBudget", Fields: []httpjson.Field{{Name: "workspace_id", Kind: httpjson.String, Required: true}, {Name: "monthly_usd", Kind: serdejson.Float64, Required: true}}}
var providerBudgetSchema = httpjson.Schema{Name: "ProviderBudget", Fields: []httpjson.Field{{Name: "provider", Kind: httpjson.String, Required: true}, {Name: "monthly_usd", Kind: serdejson.Float64, Required: true}}}
var budgetSchema = httpjson.Schema{Name: "UsageBudgetConfig", Fields: []httpjson.Field{{Name: "enforce", Kind: httpjson.Bool, Default: true}, {Name: "block_on_exceed", Kind: httpjson.Bool, Default: true}, {Name: "window_days", Kind: serdejson.Uint32, Default: true}, {Name: "workspaces", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &wsBudgetSchema}}, {Name: "providers", Kind: httpjson.Array, Default: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &providerBudgetSchema}}}}

func number[T uint32 | uint64 | float64](m map[string]json.RawMessage, k string) T {
	var n T
	if raw := m[k]; len(raw) > 0 {
		if _, isFloat := any(n).(float64); isFloat && string(raw) != "null" {
			if normalized, e := serdejson.NormalizeNumber(string(raw)); e == nil {
				raw = json.RawMessage(normalized)
			}
		}
		_ = json.Unmarshal(raw, &n)
	}
	return n
}
func stringValue(m map[string]json.RawMessage, k string) string {
	v := httpjson.StringField(m, k)
	if v == nil {
		return ""
	}
	return *v
}
func present(m map[string]json.RawMessage, k string) bool {
	return len(m[k]) > 0 && string(m[k]) != "null"
}
func decodeBudget(w http.ResponseWriter, r *http.Request) (budget.Config, bool) {
	m, ok := httpjson.Decode(w, r, budgetSchema)
	if !ok {
		return budget.Config{}, false
	}
	raw, _ := json.Marshal(m)
	var c budget.Config
	if e := c.UnmarshalJSON(raw); e != nil {
		httpjson.Text(w, 422, "Failed to deserialize the JSON body into the target type: "+e.Error())
		return c, false
	}
	return c, true
}

// Query rejects duplicate known fields like serde_urlencoded's struct visitor;
// unknown fields are ignored. Invalid percent escapes are lossy as form_urlencoded.
func query(w http.ResponseWriter, r *http.Request, fields map[string]string) (map[string]string, bool) {
	out := map[string]string{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		k = decodeForm(k)
		v = decodeForm(v)
		kind, known := fields[k]
		if !known {
			continue
		}
		if _, has := out[k]; has {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return nil, false
		}
		if kind == "u32" {
			text := v
			if strings.HasPrefix(text, "+") {
				text = text[1:]
			}
			_, e := strconv.ParseUint(text, 10, 32)
			if e != nil {
				detail := "invalid digit found in string"
				if text == "" {
					detail = "cannot parse integer from empty string"
				} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
					detail = "number too large to fit in target type"
				}
				httpjson.Text(w, 400, "Failed to deserialize query string: "+detail)
				return nil, false
			}
		}
		if kind == "bool" && v != "true" && v != "false" {
			httpjson.Text(w, 400, "Failed to deserialize query string: provided string was not `true` or `false`")
			return nil, false
		}
		out[k] = v
	}
	return out, true
}
func decodeForm(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '+':
			out.WriteByte(' ')
		case s[i] == '%' && i+2 < len(s):
			if b, e := strconv.ParseUint(s[i+1:i+3], 16, 8); e == nil {
				out.WriteByte(byte(b))
				i += 2
			} else {
				out.WriteByte(s[i])
			}
		default:
			out.WriteByte(s[i])
		}
	}
	return strings.ToValidUTF8(out.String(), "\ufffd")
}
func days(q map[string]string, key string, fallback, cap uint32) uint32 {
	n := fallback
	if v, has := q[key]; has {
		parsed, _ := strconv.ParseUint(strings.TrimPrefix(v, "+"), 10, 32)
		n = uint32(parsed)
	}
	return max(uint32(1), min(n, cap))
}
