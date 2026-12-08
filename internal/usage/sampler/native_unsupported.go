//go:build !darwin || !cgo || usage_sampler_fixture

package sampler

import "errors"

// The supported production platform is macOS. Fixture builds never substitute
// fabricated host samples for a missing native collector.
func New() (*Sampler, error) {
	return nil, errors.New("usage sampler: native Darwin collector unavailable")
}
