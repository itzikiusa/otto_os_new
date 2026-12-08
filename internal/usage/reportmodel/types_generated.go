// Code generated from pinned otto-usage/src/types.rs by testdata/generate_models.py; DO NOT EDIT.
package reportmodel

import (
	"encoding/json"
	"otto/internal/serdejson"
	"otto/internal/usage/ccusage"
)

type TokenTotals = ccusage.TokenTotals
type DailyModelUsage = ccusage.DailyModelUsage
type sourceFloat float64

func (f sourceFloat) MarshalJSON() ([]byte, error) { return serdejson.MarshalFloat64(float64(f)), nil }

type ProviderUsage struct {
	Provider         string  `json:"provider"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func providerUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ProviderUsage", Fields: []serdejson.Field{
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeProviderUsage(value any) (ProviderUsage, error) {
	out := ProviderUsage{}
	fields, err := valueStruct(value, providerUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}
func (out *ProviderUsage) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, providerUsageSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeProviderUsage(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out ProviderUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Provider         string      `json:"provider"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{
		out.Provider,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
	})
}

type DailyUsage struct {
	Day              string  `json:"day"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func dailyUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "DailyUsage", Fields: []serdejson.Field{
		{Name: "day", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeDailyUsage(value any) (DailyUsage, error) {
	out := DailyUsage{}
	fields, err := valueStruct(value, dailyUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["day"]; exists {
		out.Day = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}
func (out *DailyUsage) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, dailyUsageSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeDailyUsage(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out DailyUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Day              string      `json:"day"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{
		out.Day,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
	})
}

type SessionUsage struct {
	SessionID        string  `json:"session_id"`
	WorkspaceID      string  `json:"workspace_id"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	LastActive       string  `json:"last_active"`
	Title            *string `json:"title"`
	Kind             *string `json:"kind"`
	WorkspaceName    *string `json:"workspace_name"`
	FallbackPriced   bool    `json:"fallback_priced"`
}

func sessionUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "SessionUsage", Fields: []serdejson.Field{
		{Name: "session_id", Kind: serdejson.String, Required: true},
		{Name: "workspace_id", Kind: serdejson.String, Required: true},
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "model", Kind: serdejson.String, Default: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
		{Name: "last_active", Kind: serdejson.String, Required: true},
		{Name: "title", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "kind", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "workspace_name", Kind: serdejson.String, Nullable: true, Default: true},
		{Name: "fallback_priced", Kind: serdejson.Bool, Default: true},
	}}
}
func decodeSessionUsage(value any) (SessionUsage, error) {
	out := SessionUsage{}
	fields, err := valueStruct(value, sessionUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["session_id"]; exists {
		out.SessionID = value.(string)
	}
	if value, exists := fields["workspace_id"]; exists {
		out.WorkspaceID = value.(string)
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["model"]; exists {
		out.Model = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	if value, exists := fields["last_active"]; exists {
		out.LastActive = value.(string)
	}
	if value, exists := fields["title"]; exists {
		if value != nil {
			parsed := value.(string)
			out.Title = &parsed
		}
	}
	if value, exists := fields["kind"]; exists {
		if value != nil {
			parsed := value.(string)
			out.Kind = &parsed
		}
	}
	if value, exists := fields["workspace_name"]; exists {
		if value != nil {
			parsed := value.(string)
			out.WorkspaceName = &parsed
		}
	}
	if value, exists := fields["fallback_priced"]; exists {
		out.FallbackPriced = value.(bool)
	}
	return out, nil
}
func (out *SessionUsage) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, sessionUsageSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeSessionUsage(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out SessionUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		SessionID        string      `json:"session_id"`
		WorkspaceID      string      `json:"workspace_id"`
		Provider         string      `json:"provider"`
		Model            string      `json:"model"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
		LastActive       string      `json:"last_active"`
		Title            *string     `json:"title"`
		Kind             *string     `json:"kind"`
		WorkspaceName    *string     `json:"workspace_name"`
		FallbackPriced   bool        `json:"fallback_priced"`
	}{
		out.SessionID,
		out.WorkspaceID,
		out.Provider,
		out.Model,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
		out.LastActive,
		out.Title,
		out.Kind,
		out.WorkspaceName,
		out.FallbackPriced,
	})
}

type FeatureUsage struct {
	Feature          string  `json:"feature"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	Sessions         uint64  `json:"sessions"`
}

func featureUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "FeatureUsage", Fields: []serdejson.Field{
		{Name: "feature", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
		{Name: "sessions", Kind: serdejson.Uint64, Default: true},
	}}
}
func decodeFeatureUsage(value any) (FeatureUsage, error) {
	out := FeatureUsage{}
	fields, err := valueStruct(value, featureUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["feature"]; exists {
		out.Feature = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	if value, exists := fields["sessions"]; exists {
		out.Sessions = value.(uint64)
	}
	return out, nil
}
func (out *FeatureUsage) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, featureUsageSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeFeatureUsage(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out FeatureUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Feature          string      `json:"feature"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
		Sessions         uint64      `json:"sessions"`
	}{
		out.Feature,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
		out.Sessions,
	})
}

type SessionTotals struct {
	SessionID        string  `json:"session_id"`
	WorkspaceID      string  `json:"workspace_id"`
	Provider         string  `json:"provider"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	Model            string  `json:"model"`
	LastActive       string  `json:"last_active"`
}

func sessionTotalsSchema() serdejson.Schema {
	return serdejson.Schema{Name: "SessionTotals", Fields: []serdejson.Field{
		{Name: "session_id", Kind: serdejson.String, Required: true},
		{Name: "workspace_id", Kind: serdejson.String, Required: true},
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
		{Name: "model", Kind: serdejson.String, Default: true},
		{Name: "last_active", Kind: serdejson.String, Default: true},
	}}
}
func decodeSessionTotals(value any) (SessionTotals, error) {
	out := SessionTotals{}
	fields, err := valueStruct(value, sessionTotalsSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["session_id"]; exists {
		out.SessionID = value.(string)
	}
	if value, exists := fields["workspace_id"]; exists {
		out.WorkspaceID = value.(string)
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	if value, exists := fields["model"]; exists {
		out.Model = value.(string)
	}
	if value, exists := fields["last_active"]; exists {
		out.LastActive = value.(string)
	}
	return out, nil
}
func (out *SessionTotals) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, sessionTotalsSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeSessionTotals(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out SessionTotals) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		SessionID        string      `json:"session_id"`
		WorkspaceID      string      `json:"workspace_id"`
		Provider         string      `json:"provider"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{
		out.SessionID,
		out.WorkspaceID,
		out.Provider,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
	})
}

type AttributionRow struct {
	Key      string  `json:"key"`
	CostUSD  float64 `json:"cost_usd"`
	Tokens   uint64  `json:"tokens"`
	Sessions uint64  `json:"sessions"`
}

func attributionRowSchema() serdejson.Schema {
	return serdejson.Schema{Name: "AttributionRow", Fields: []serdejson.Field{
		{Name: "key", Kind: serdejson.String, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true, Aliases: []string{"cost"}},
		{Name: "tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "sessions", Kind: serdejson.Uint64, Required: true},
	}}
}
func decodeAttributionRow(value any) (AttributionRow, error) {
	out := AttributionRow{}
	fields, err := valueStruct(value, attributionRowSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["key"]; exists {
		out.Key = value.(string)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	if value, exists := fields["tokens"]; exists {
		out.Tokens = value.(uint64)
	}
	if value, exists := fields["sessions"]; exists {
		out.Sessions = value.(uint64)
	}
	return out, nil
}
func (out *AttributionRow) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, attributionRowSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeAttributionRow(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out AttributionRow) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Key      string      `json:"key"`
		CostUSD  sourceFloat `json:"cost_usd"`
		Tokens   uint64      `json:"tokens"`
		Sessions uint64      `json:"sessions"`
	}{
		out.Key,
		sourceFloat(out.CostUSD),
		out.Tokens,
		out.Sessions,
	})
}

type ForecastReq struct {
	Feature   string  `json:"feature"`
	Provider  string  `json:"provider"`
	EstTokens *uint64 `json:"est_tokens"`
}

func forecastReqSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ForecastReq", Fields: []serdejson.Field{
		{Name: "feature", Kind: serdejson.String, Required: true},
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "est_tokens", Kind: serdejson.Uint64, Nullable: true},
	}}
}
func decodeForecastReq(value any) (ForecastReq, error) {
	out := ForecastReq{}
	fields, err := valueStruct(value, forecastReqSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["feature"]; exists {
		out.Feature = value.(string)
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["est_tokens"]; exists {
		if value != nil {
			parsed := value.(uint64)
			out.EstTokens = &parsed
		}
	}
	return out, nil
}
func (out *ForecastReq) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, forecastReqSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeForecastReq(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out ForecastReq) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Feature   string  `json:"feature"`
		Provider  string  `json:"provider"`
		EstTokens *uint64 `json:"est_tokens"`
	}{
		out.Feature,
		out.Provider,
		out.EstTokens,
	})
}

type ForecastResp struct {
	ProjectedCostUSD float64 `json:"projected_cost_usd"`
	Basis            string  `json:"basis"`
}

func forecastRespSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ForecastResp", Fields: []serdejson.Field{
		{Name: "projected_cost_usd", Kind: serdejson.Float64, Required: true},
		{Name: "basis", Kind: serdejson.String, Required: true},
	}}
}
func decodeForecastResp(value any) (ForecastResp, error) {
	out := ForecastResp{}
	fields, err := valueStruct(value, forecastRespSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["projected_cost_usd"]; exists {
		out.ProjectedCostUSD = value.(float64)
	}
	if value, exists := fields["basis"]; exists {
		out.Basis = value.(string)
	}
	return out, nil
}
func (out *ForecastResp) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, forecastRespSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeForecastResp(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out ForecastResp) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ProjectedCostUSD sourceFloat `json:"projected_cost_usd"`
		Basis            string      `json:"basis"`
	}{
		sourceFloat(out.ProjectedCostUSD),
		out.Basis,
	})
}

type UsageSummary struct {
	Days                  uint32            `json:"days"`
	TotalEvents           uint64            `json:"total_events"`
	TotalInputTokens      uint64            `json:"total_input_tokens"`
	TotalOutputTokens     uint64            `json:"total_output_tokens"`
	TotalCacheReadTokens  uint64            `json:"total_cache_read_tokens"`
	TotalCacheWriteTokens uint64            `json:"total_cache_write_tokens"`
	TotalTokens           uint64            `json:"total_tokens"`
	TotalCostUSD          float64           `json:"total_cost_usd"`
	Providers             []ProviderUsage   `json:"providers"`
	Daily                 []DailyUsage      `json:"daily"`
	Sessions              []SessionUsage    `json:"sessions"`
	ByKind                []FeatureUsage    `json:"by_kind"`
	Models                []ModelUsage      `json:"models"`
	DailyModels           []DailyModelUsage `json:"daily_models"`
	Scope                 string            `json:"scope"`
}

func usageSummarySchema() serdejson.Schema {
	return serdejson.Schema{Name: "UsageSummary", Fields: []serdejson.Field{
		{Name: "days", Kind: serdejson.Uint32, Required: true},
		{Name: "total_events", Kind: serdejson.Uint64, Required: true},
		{Name: "total_input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "total_output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "total_cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "total_cost_usd", Kind: serdejson.Float64, Required: true},
		{Name: "providers", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(providerUsageSchema())}, Required: true},
		{Name: "daily", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(dailyUsageSchema())}, Required: true},
		{Name: "sessions", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(sessionUsageSchema())}, Required: true},
		{Name: "by_kind", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(featureUsageSchema())}, Default: true},
		{Name: "models", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(modelUsageSchema())}, Default: true},
		{Name: "daily_models", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(dailyModelUsageSchema())}, Default: true},
		{Name: "scope", Kind: serdejson.String, Default: true},
	}}
}
func decodeUsageSummary(value any) (UsageSummary, error) {
	out := UsageSummary{}
	out.Providers = []ProviderUsage{}
	out.Daily = []DailyUsage{}
	out.Sessions = []SessionUsage{}
	out.ByKind = []FeatureUsage{}
	out.Models = []ModelUsage{}
	out.DailyModels = []DailyModelUsage{}
	out.Scope = "all"
	fields, err := valueStruct(value, usageSummarySchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["days"]; exists {
		out.Days = value.(uint32)
	}
	if value, exists := fields["total_events"]; exists {
		out.TotalEvents = value.(uint64)
	}
	if value, exists := fields["total_input_tokens"]; exists {
		out.TotalInputTokens = value.(uint64)
	}
	if value, exists := fields["total_output_tokens"]; exists {
		out.TotalOutputTokens = value.(uint64)
	}
	if value, exists := fields["total_cache_read_tokens"]; exists {
		out.TotalCacheReadTokens = value.(uint64)
	}
	if value, exists := fields["total_cache_write_tokens"]; exists {
		out.TotalCacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["total_cost_usd"]; exists {
		out.TotalCostUSD = value.(float64)
	}
	if value, exists := fields["providers"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeProviderUsage(element)
			if err != nil {
				return out, err
			}
			out.Providers = append(out.Providers, parsed)
		}
	}
	if value, exists := fields["daily"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeDailyUsage(element)
			if err != nil {
				return out, err
			}
			out.Daily = append(out.Daily, parsed)
		}
	}
	if value, exists := fields["sessions"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeSessionUsage(element)
			if err != nil {
				return out, err
			}
			out.Sessions = append(out.Sessions, parsed)
		}
	}
	if value, exists := fields["by_kind"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeFeatureUsage(element)
			if err != nil {
				return out, err
			}
			out.ByKind = append(out.ByKind, parsed)
		}
	}
	if value, exists := fields["models"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeModelUsage(element)
			if err != nil {
				return out, err
			}
			out.Models = append(out.Models, parsed)
		}
	}
	if value, exists := fields["daily_models"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeDailyModelUsage(element)
			if err != nil {
				return out, err
			}
			out.DailyModels = append(out.DailyModels, parsed)
		}
	}
	if value, exists := fields["scope"]; exists {
		out.Scope = value.(string)
	}
	return out, nil
}
func (out *UsageSummary) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, usageSummarySchema())
	if err != nil {
		return err
	}
	parsed, err := decodeUsageSummary(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out UsageSummary) MarshalJSON() ([]byte, error) {
	if out.Providers == nil {
		out.Providers = []ProviderUsage{}
	}
	if out.Daily == nil {
		out.Daily = []DailyUsage{}
	}
	if out.Sessions == nil {
		out.Sessions = []SessionUsage{}
	}
	if out.ByKind == nil {
		out.ByKind = []FeatureUsage{}
	}
	if out.Models == nil {
		out.Models = []ModelUsage{}
	}
	if out.DailyModels == nil {
		out.DailyModels = []DailyModelUsage{}
	}
	return json.Marshal(struct {
		Days                  uint32            `json:"days"`
		TotalEvents           uint64            `json:"total_events"`
		TotalInputTokens      uint64            `json:"total_input_tokens"`
		TotalOutputTokens     uint64            `json:"total_output_tokens"`
		TotalCacheReadTokens  uint64            `json:"total_cache_read_tokens"`
		TotalCacheWriteTokens uint64            `json:"total_cache_write_tokens"`
		TotalTokens           uint64            `json:"total_tokens"`
		TotalCostUSD          sourceFloat       `json:"total_cost_usd"`
		Providers             []ProviderUsage   `json:"providers"`
		Daily                 []DailyUsage      `json:"daily"`
		Sessions              []SessionUsage    `json:"sessions"`
		ByKind                []FeatureUsage    `json:"by_kind"`
		Models                []ModelUsage      `json:"models"`
		DailyModels           []DailyModelUsage `json:"daily_models"`
		Scope                 string            `json:"scope"`
	}{
		out.Days,
		out.TotalEvents,
		out.TotalInputTokens,
		out.TotalOutputTokens,
		out.TotalCacheReadTokens,
		out.TotalCacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.TotalCostUSD),
		out.Providers,
		out.Daily,
		out.Sessions,
		out.ByKind,
		out.Models,
		out.DailyModels,
		out.Scope,
	})
}

type ModelUsage struct {
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func modelUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "ModelUsage", Fields: []serdejson.Field{
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "model", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeModelUsage(value any) (ModelUsage, error) {
	out := ModelUsage{}
	fields, err := valueStruct(value, modelUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["model"]; exists {
		out.Model = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}
func (out *ModelUsage) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, modelUsageSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeModelUsage(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out ModelUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Provider         string      `json:"provider"`
		Model            string      `json:"model"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{
		out.Provider,
		out.Model,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
	})
}
func dailyModelUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "DailyModelUsage", Fields: []serdejson.Field{
		{Name: "day", Kind: serdejson.String, Required: true},
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "model", Kind: serdejson.String, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeDailyModelUsage(value any) (DailyModelUsage, error) {
	out := DailyModelUsage{}
	fields, err := valueStruct(value, dailyModelUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["day"]; exists {
		out.Day = value.(string)
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["model"]; exists {
		out.Model = value.(string)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}

type MonthlyUsage struct {
	Month            string  `json:"month"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func monthlyUsageSchema() serdejson.Schema {
	return serdejson.Schema{Name: "MonthlyUsage", Fields: []serdejson.Field{
		{Name: "month", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Default: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeMonthlyUsage(value any) (MonthlyUsage, error) {
	out := MonthlyUsage{}
	fields, err := valueStruct(value, monthlyUsageSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["month"]; exists {
		out.Month = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}
func (out *MonthlyUsage) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, monthlyUsageSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeMonthlyUsage(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out MonthlyUsage) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Month            string      `json:"month"`
		Events           uint64      `json:"events"`
		InputTokens      uint64      `json:"input_tokens"`
		OutputTokens     uint64      `json:"output_tokens"`
		CacheReadTokens  uint64      `json:"cache_read_tokens"`
		CacheWriteTokens uint64      `json:"cache_write_tokens"`
		TotalTokens      uint64      `json:"total_tokens"`
		CostUSD          sourceFloat `json:"cost_usd"`
	}{
		out.Month,
		out.Events,
		out.InputTokens,
		out.OutputTokens,
		out.CacheReadTokens,
		out.CacheWriteTokens,
		out.TotalTokens,
		sourceFloat(out.CostUSD),
	})
}

type UsageReport struct {
	Days        uint32            `json:"days"`
	GeneratedAt string            `json:"generated_at"`
	PricedAsOf  string            `json:"priced_as_of"`
	Scope       string            `json:"scope"`
	OttoOnly    bool              `json:"otto_only"`
	Totals      TokenTotals       `json:"totals"`
	Daily       []DailyUsage      `json:"daily"`
	Monthly     []MonthlyUsage    `json:"monthly"`
	Models      []ModelUsage      `json:"models"`
	DailyModels []DailyModelUsage `json:"daily_models"`
	Sessions    []SessionUsage    `json:"sessions"`
}

func usageReportSchema() serdejson.Schema {
	return serdejson.Schema{Name: "UsageReport", Fields: []serdejson.Field{
		{Name: "days", Kind: serdejson.Uint32, Required: true},
		{Name: "generated_at", Kind: serdejson.String, Required: true},
		{Name: "priced_as_of", Kind: serdejson.String, Required: true},
		{Name: "scope", Kind: serdejson.String, Required: true},
		{Name: "otto_only", Kind: serdejson.Bool, Required: true},
		{Name: "totals", Kind: serdejson.Struct, Schema: schemaPointer(tokenTotalsSchema()), Required: true},
		{Name: "daily", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(dailyUsageSchema())}, Required: true},
		{Name: "monthly", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(monthlyUsageSchema())}, Required: true},
		{Name: "models", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(modelUsageSchema())}, Required: true},
		{Name: "daily_models", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(dailyModelUsageSchema())}, Required: true},
		{Name: "sessions", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: schemaPointer(sessionUsageSchema())}, Required: true},
	}}
}
func decodeUsageReport(value any) (UsageReport, error) {
	out := UsageReport{}
	out.Daily = []DailyUsage{}
	out.Monthly = []MonthlyUsage{}
	out.Models = []ModelUsage{}
	out.DailyModels = []DailyModelUsage{}
	out.Sessions = []SessionUsage{}
	fields, err := valueStruct(value, usageReportSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["days"]; exists {
		out.Days = value.(uint32)
	}
	if value, exists := fields["generated_at"]; exists {
		out.GeneratedAt = value.(string)
	}
	if value, exists := fields["priced_as_of"]; exists {
		out.PricedAsOf = value.(string)
	}
	if value, exists := fields["scope"]; exists {
		out.Scope = value.(string)
	}
	if value, exists := fields["otto_only"]; exists {
		out.OttoOnly = value.(bool)
	}
	if value, exists := fields["totals"]; exists {
		parsed, err := decodeTokenTotals(value)
		if err != nil {
			return out, err
		}
		out.Totals = parsed
	}
	if value, exists := fields["daily"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeDailyUsage(element)
			if err != nil {
				return out, err
			}
			out.Daily = append(out.Daily, parsed)
		}
	}
	if value, exists := fields["monthly"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeMonthlyUsage(element)
			if err != nil {
				return out, err
			}
			out.Monthly = append(out.Monthly, parsed)
		}
	}
	if value, exists := fields["models"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeModelUsage(element)
			if err != nil {
				return out, err
			}
			out.Models = append(out.Models, parsed)
		}
	}
	if value, exists := fields["daily_models"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeDailyModelUsage(element)
			if err != nil {
				return out, err
			}
			out.DailyModels = append(out.DailyModels, parsed)
		}
	}
	if value, exists := fields["sessions"]; exists {
		for _, element := range value.([]any) {
			parsed, err := decodeSessionUsage(element)
			if err != nil {
				return out, err
			}
			out.Sessions = append(out.Sessions, parsed)
		}
	}
	return out, nil
}
func (out *UsageReport) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, usageReportSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeUsageReport(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out UsageReport) MarshalJSON() ([]byte, error) {
	if out.Daily == nil {
		out.Daily = []DailyUsage{}
	}
	if out.Monthly == nil {
		out.Monthly = []MonthlyUsage{}
	}
	if out.Models == nil {
		out.Models = []ModelUsage{}
	}
	if out.DailyModels == nil {
		out.DailyModels = []DailyModelUsage{}
	}
	if out.Sessions == nil {
		out.Sessions = []SessionUsage{}
	}
	return json.Marshal(struct {
		Days        uint32            `json:"days"`
		GeneratedAt string            `json:"generated_at"`
		PricedAsOf  string            `json:"priced_as_of"`
		Scope       string            `json:"scope"`
		OttoOnly    bool              `json:"otto_only"`
		Totals      TokenTotals       `json:"totals"`
		Daily       []DailyUsage      `json:"daily"`
		Monthly     []MonthlyUsage    `json:"monthly"`
		Models      []ModelUsage      `json:"models"`
		DailyModels []DailyModelUsage `json:"daily_models"`
		Sessions    []SessionUsage    `json:"sessions"`
	}{
		out.Days,
		out.GeneratedAt,
		out.PricedAsOf,
		out.Scope,
		out.OttoOnly,
		out.Totals,
		out.Daily,
		out.Monthly,
		out.Models,
		out.DailyModels,
		out.Sessions,
	})
}
func tokenTotalsSchema() serdejson.Schema {
	return serdejson.Schema{Name: "TokenTotals", Fields: []serdejson.Field{
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeTokenTotals(value any) (TokenTotals, error) {
	out := TokenTotals{}
	fields, err := valueStruct(value, tokenTotalsSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}

type UsageStatus struct {
	Available           bool          `json:"available"`
	Enabled             bool          `json:"enabled"`
	Binary              *string       `json:"binary"`
	Version             *string       `json:"version"`
	DataDir             string        `json:"data_dir"`
	RetentionDays       uint32        `json:"retention_days"`
	MetricsIntervalSecs uint64        `json:"metrics_interval_secs"`
	UsageRows           uint64        `json:"usage_rows"`
	MetricRows          uint64        `json:"metric_rows"`
	DiskBytes           uint64        `json:"disk_bytes"`
	PricedAsOf          string        `json:"priced_as_of"`
	Tailer              *TailerStatus `json:"tailer"`
}

func usageStatusSchema() serdejson.Schema {
	return serdejson.Schema{Name: "UsageStatus", Fields: []serdejson.Field{
		{Name: "available", Kind: serdejson.Bool, Required: true},
		{Name: "enabled", Kind: serdejson.Bool, Required: true},
		{Name: "binary", Kind: serdejson.String, Nullable: true},
		{Name: "version", Kind: serdejson.String, Nullable: true},
		{Name: "data_dir", Kind: serdejson.String, Required: true},
		{Name: "retention_days", Kind: serdejson.Uint32, Required: true},
		{Name: "metrics_interval_secs", Kind: serdejson.Uint64, Required: true},
		{Name: "usage_rows", Kind: serdejson.Uint64, Required: true},
		{Name: "metric_rows", Kind: serdejson.Uint64, Required: true},
		{Name: "disk_bytes", Kind: serdejson.Uint64, Required: true},
		{Name: "priced_as_of", Kind: serdejson.String, Required: true},
		{Name: "tailer", Kind: serdejson.Struct, Schema: schemaPointer(tailerStatusSchema()), Nullable: true, Default: true},
	}}
}
func decodeUsageStatus(value any) (UsageStatus, error) {
	out := UsageStatus{}
	fields, err := valueStruct(value, usageStatusSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["available"]; exists {
		out.Available = value.(bool)
	}
	if value, exists := fields["enabled"]; exists {
		out.Enabled = value.(bool)
	}
	if value, exists := fields["binary"]; exists {
		if value != nil {
			parsed := value.(string)
			out.Binary = &parsed
		}
	}
	if value, exists := fields["version"]; exists {
		if value != nil {
			parsed := value.(string)
			out.Version = &parsed
		}
	}
	if value, exists := fields["data_dir"]; exists {
		out.DataDir = value.(string)
	}
	if value, exists := fields["retention_days"]; exists {
		out.RetentionDays = value.(uint32)
	}
	if value, exists := fields["metrics_interval_secs"]; exists {
		out.MetricsIntervalSecs = value.(uint64)
	}
	if value, exists := fields["usage_rows"]; exists {
		out.UsageRows = value.(uint64)
	}
	if value, exists := fields["metric_rows"]; exists {
		out.MetricRows = value.(uint64)
	}
	if value, exists := fields["disk_bytes"]; exists {
		out.DiskBytes = value.(uint64)
	}
	if value, exists := fields["priced_as_of"]; exists {
		out.PricedAsOf = value.(string)
	}
	if value, exists := fields["tailer"]; exists {
		if value != nil {
			parsed, err := decodeTailerStatus(value)
			if err != nil {
				return out, err
			}
			out.Tailer = &parsed
		}
	}
	return out, nil
}
func (out *UsageStatus) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, usageStatusSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeUsageStatus(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out UsageStatus) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Available           bool          `json:"available"`
		Enabled             bool          `json:"enabled"`
		Binary              *string       `json:"binary"`
		Version             *string       `json:"version"`
		DataDir             string        `json:"data_dir"`
		RetentionDays       uint32        `json:"retention_days"`
		MetricsIntervalSecs uint64        `json:"metrics_interval_secs"`
		UsageRows           uint64        `json:"usage_rows"`
		MetricRows          uint64        `json:"metric_rows"`
		DiskBytes           uint64        `json:"disk_bytes"`
		PricedAsOf          string        `json:"priced_as_of"`
		Tailer              *TailerStatus `json:"tailer,omitempty"`
	}{
		out.Available,
		out.Enabled,
		out.Binary,
		out.Version,
		out.DataDir,
		out.RetentionDays,
		out.MetricsIntervalSecs,
		out.UsageRows,
		out.MetricRows,
		out.DiskBytes,
		out.PricedAsOf,
		out.Tailer,
	})
}

type TailerStatus struct {
	State TailerState `json:"state"`
	Cause *string     `json:"cause"`
}

func tailerStatusSchema() serdejson.Schema {
	return serdejson.Schema{Name: "TailerStatus", Fields: []serdejson.Field{
		{Name: "state", Kind: serdejson.Enum, Variants: []string{"running", "retrying", "stopped"}, Required: true},
		{Name: "cause", Kind: serdejson.String, Nullable: true, Default: true},
	}}
}
func decodeTailerStatus(value any) (TailerStatus, error) {
	out := TailerStatus{}
	fields, err := valueStruct(value, tailerStatusSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["state"]; exists {
		out.State = TailerState(value.(string))
	}
	if value, exists := fields["cause"]; exists {
		if value != nil {
			parsed := value.(string)
			out.Cause = &parsed
		}
	}
	return out, nil
}
func (out *TailerStatus) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, tailerStatusSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeTailerStatus(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func (out TailerStatus) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		State TailerState `json:"state"`
		Cause *string     `json:"cause"`
	}{
		out.State,
		out.Cause,
	})
}

type DayModelRow struct {
	Day              string  `json:"day"`
	Provider         string  `json:"provider"`
	Model            string  `json:"model"`
	Events           uint64  `json:"events"`
	InputTokens      uint64  `json:"input_tokens"`
	OutputTokens     uint64  `json:"output_tokens"`
	CacheReadTokens  uint64  `json:"cache_read_tokens"`
	CacheWriteTokens uint64  `json:"cache_write_tokens"`
	TotalTokens      uint64  `json:"total_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func dayModelRowSchema() serdejson.Schema {
	return serdejson.Schema{Name: "DayModelRow", Fields: []serdejson.Field{
		{Name: "day", Kind: serdejson.String, Required: true},
		{Name: "provider", Kind: serdejson.String, Required: true},
		{Name: "model", Kind: serdejson.String, Required: true},
		{Name: "events", Kind: serdejson.Uint64, Required: true},
		{Name: "input_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "output_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_read_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cache_write_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "total_tokens", Kind: serdejson.Uint64, Required: true},
		{Name: "cost_usd", Kind: serdejson.Float64, Required: true},
	}}
}
func decodeDayModelRow(value any) (DayModelRow, error) {
	out := DayModelRow{}
	fields, err := valueStruct(value, dayModelRowSchema())
	if err != nil {
		return out, err
	}
	if value, exists := fields["day"]; exists {
		out.Day = value.(string)
	}
	if value, exists := fields["provider"]; exists {
		out.Provider = value.(string)
	}
	if value, exists := fields["model"]; exists {
		out.Model = value.(string)
	}
	if value, exists := fields["events"]; exists {
		out.Events = value.(uint64)
	}
	if value, exists := fields["input_tokens"]; exists {
		out.InputTokens = value.(uint64)
	}
	if value, exists := fields["output_tokens"]; exists {
		out.OutputTokens = value.(uint64)
	}
	if value, exists := fields["cache_read_tokens"]; exists {
		out.CacheReadTokens = value.(uint64)
	}
	if value, exists := fields["cache_write_tokens"]; exists {
		out.CacheWriteTokens = value.(uint64)
	}
	if value, exists := fields["total_tokens"]; exists {
		out.TotalTokens = value.(uint64)
	}
	if value, exists := fields["cost_usd"]; exists {
		out.CostUSD = value.(float64)
	}
	return out, nil
}
func (out *DayModelRow) UnmarshalJSON(raw []byte) error {
	value, err := rawStruct(raw, dayModelRowSchema())
	if err != nil {
		return err
	}
	parsed, err := decodeDayModelRow(value)
	if err == nil {
		*out = parsed
	}
	return err
}
func decodeKnown[T any](value any) (T, error) {
	var out T
	switch ptr := any(&out).(type) {
	case *ProviderUsage:
		v, err := decodeProviderUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *DailyUsage:
		v, err := decodeDailyUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *SessionUsage:
		v, err := decodeSessionUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *FeatureUsage:
		v, err := decodeFeatureUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *SessionTotals:
		v, err := decodeSessionTotals(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *AttributionRow:
		v, err := decodeAttributionRow(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *ForecastReq:
		v, err := decodeForecastReq(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *ForecastResp:
		v, err := decodeForecastResp(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *UsageSummary:
		v, err := decodeUsageSummary(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *ModelUsage:
		v, err := decodeModelUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *DailyModelUsage:
		v, err := decodeDailyModelUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *MonthlyUsage:
		v, err := decodeMonthlyUsage(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *UsageReport:
		v, err := decodeUsageReport(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *TokenTotals:
		v, err := decodeTokenTotals(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *UsageStatus:
		v, err := decodeUsageStatus(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *TailerStatus:
		v, err := decodeTailerStatus(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *DayModelRow:
		v, err := decodeDayModelRow(value)
		if err != nil {
			return out, err
		}
		*ptr = v
	default:
		return out, unsupportedDestination(out)
	}
	return out, nil
}
func decodeRawKnown[T any](raw []byte) (T, error) {
	var out T
	switch ptr := any(&out).(type) {
	case *ProviderUsage:
		fields, err := rawStruct(raw, providerUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeProviderUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *DailyUsage:
		fields, err := rawStruct(raw, dailyUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeDailyUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *SessionUsage:
		fields, err := rawStruct(raw, sessionUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeSessionUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *FeatureUsage:
		fields, err := rawStruct(raw, featureUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeFeatureUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *SessionTotals:
		fields, err := rawStruct(raw, sessionTotalsSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeSessionTotals(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *AttributionRow:
		fields, err := rawStruct(raw, attributionRowSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeAttributionRow(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *ForecastReq:
		fields, err := rawStruct(raw, forecastReqSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeForecastReq(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *ForecastResp:
		fields, err := rawStruct(raw, forecastRespSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeForecastResp(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *UsageSummary:
		fields, err := rawStruct(raw, usageSummarySchema())
		if err != nil {
			return out, err
		}
		v, err := decodeUsageSummary(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *ModelUsage:
		fields, err := rawStruct(raw, modelUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeModelUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *DailyModelUsage:
		fields, err := rawStruct(raw, dailyModelUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeDailyModelUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *MonthlyUsage:
		fields, err := rawStruct(raw, monthlyUsageSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeMonthlyUsage(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *UsageReport:
		fields, err := rawStruct(raw, usageReportSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeUsageReport(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *TokenTotals:
		fields, err := rawStruct(raw, tokenTotalsSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeTokenTotals(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *UsageStatus:
		fields, err := rawStruct(raw, usageStatusSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeUsageStatus(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *TailerStatus:
		fields, err := rawStruct(raw, tailerStatusSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeTailerStatus(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	case *DayModelRow:
		fields, err := rawStruct(raw, dayModelRowSchema())
		if err != nil {
			return out, err
		}
		v, err := decodeDayModelRow(fields)
		if err != nil {
			return out, err
		}
		*ptr = v
	default:
		return out, unsupportedDestination(out)
	}
	return out, nil
}
