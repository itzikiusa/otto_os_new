//go:build vault_scale

package vault

import (
	"testing"
	"time"
)

// Source ignores this expensive10k case; coordinator owns explicit execution.
func TestSourceTenThousandNotesHotReadsWithinBudget(t *testing.T) {
	sourceScaleBudgets(t, 10_000, 150*time.Millisecond)
}

func TestSourceFiftyThousandRevisionListingUsesOnlyPathIndex(t *testing.T) {
	revisionListingScale(t, 50_000)
}
