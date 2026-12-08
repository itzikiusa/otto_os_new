// Package usage owns Otto's embedded ClickHouse usage and sibling metrics store.
package usage

import (
	"bytes"
	"encoding/json"
	"otto/internal/serdejson"
)

type Config struct {
	Enabled             bool    `json:"enabled"`
	RetentionDays       uint32  `json:"retention_days"`
	MetricsIntervalSecs uint64  `json:"metrics_interval_secs"`
	ClickHousePath      *string `json:"clickhouse_path"`
}

func DefaultConfig() Config {
	return Config{Enabled: true, RetentionDays: 180, MetricsIntervalSecs: 60}
}

// ConfigFromJSON mirrors from_value(...).unwrap_or_default(): a malformed or
// incomplete setting resets the entire value, rather than partially merging.
func ConfigFromJSON(raw []byte) Config {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return DefaultConfig()
	}
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return DefaultConfig()
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return DefaultConfig()
	}
	fields, parseErr := serdejson.Parse(canonical, serdejson.Schema{Name: "UsageConfig", Fields: []serdejson.Field{
		{Name: "enabled", Kind: serdejson.Bool, Required: true},
		{Name: "retention_days", Kind: serdejson.Uint32, Required: true},
		{Name: "metrics_interval_secs", Kind: serdejson.Uint64, Required: true},
		{Name: "clickhouse_path", Kind: serdejson.String, Nullable: true, Default: true},
	}})
	if parseErr != nil {
		return DefaultConfig()
	}
	var c Config
	_ = json.Unmarshal(fields["enabled"], &c.Enabled)
	_ = json.Unmarshal(fields["retention_days"], &c.RetentionDays)
	_ = json.Unmarshal(fields["metrics_interval_secs"], &c.MetricsIntervalSecs)
	_ = json.Unmarshal(fields["clickhouse_path"], &c.ClickHousePath)
	return c
}

func cloneConfig(c Config) Config {
	if c.ClickHousePath != nil {
		s := *c.ClickHousePath
		c.ClickHousePath = &s
	}
	return c
}
