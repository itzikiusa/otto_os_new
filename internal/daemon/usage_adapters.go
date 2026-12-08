package daemon

import (
	"otto/internal/usage"
	"otto/internal/usage/tailer"
)

// UsageAdapters supplies explicit host implementations for isolated fixtures.
// Nil preserves source production discovery, native watchers and native sampling.
// These adapters never replace authentication, policy, configuration or activation.
type UsageAdapters struct {
	Engine         usage.EngineOptions
	WatchFactory   tailer.WatchFactory
	Clock          usage.RuntimeClock
	SamplerFactory func() (usage.RuntimeSampler, error)
}
