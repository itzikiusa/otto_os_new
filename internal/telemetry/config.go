package telemetry

import (
	"errors"
	"math"
)

func DefaultConfig() Config {
	return Config{TracesDays: 1, LogsDays: 2, MetricsDays: 7, AnalysisIntervalHours: 24, AnalysisWindowHours: 24, SuggestionLimit: 100, SlowThresholdMS: 100, MinSamples: 3, SampleIntervalSecs: 5, CPUSpikePercent: 80, RSSSpikeMB: 256}
}
func DecodeConfig(raw []byte) (Config, error) {
	var v Config
	e := v.UnmarshalJSON(raw)
	return v, e
}
func (c Config) Validate() error {
	if c.TracesDays < 1 || c.TracesDays > 30 || c.LogsDays < 1 || c.LogsDays > 30 || c.MetricsDays < 1 || c.MetricsDays > 90 {
		return errors.New("retention must be 1–30 days for traces/logs and 1–90 days for metrics")
	}
	if c.AnalysisIntervalHours < 1 || c.AnalysisIntervalHours > 168 || c.AnalysisWindowHours < 1 || c.AnalysisWindowHours > c.TracesDays*24 || c.SuggestionLimit < 1 || c.SuggestionLimit > 100 || c.MinSamples < 1 || c.MinSamples > 10000 || c.SampleIntervalSecs < 2 || c.SampleIntervalSecs > 60 {
		return errors.New("analysis interval, window, limit, sample count or sampling interval is out of range")
	}
	if !finiteRange(c.SlowThresholdMS, 1, 60000) || !finiteRange(c.CPUSpikePercent, 1, 10000) || !finiteRange(c.RSSSpikeMB, 16, 65536) {
		return errors.New("telemetry thresholds are out of range")
	}
	return nil
}
func finiteRange(v, min, max float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= min && v <= max
}
