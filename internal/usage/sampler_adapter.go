package usage

import "otto/internal/usage/sampler"

// MetricsSampler owns the source blocking 200ms sampling state. Hosts run Sample
// off their request path, then pass its real result to Engine.StoreMetric.
type MetricsSampler struct{ native *sampler.Sampler }

func NewMetricsSampler() (*MetricsSampler, error) {
	native, err := sampler.New()
	if err != nil {
		return nil, err
	}
	return &MetricsSampler{native}, nil
}
func (s *MetricsSampler) Sample(activeSessions uint32) Metric {
	return MetricFromSample(s.native.Sample(activeSessions))
}
func (s *MetricsSampler) Host() string              { return s.native.Host() }
func MetricFromSample(metric sampler.Metric) Metric { return Metric(metric) }

// MetricsInterval returns exact configured seconds, avoiding a narrowing cast
// from Rust's u64 seconds into Go's signed nanosecond Duration.
func (e *Engine) MetricsInterval() uint64 { return max(e.Config().MetricsIntervalSecs, 5) }
