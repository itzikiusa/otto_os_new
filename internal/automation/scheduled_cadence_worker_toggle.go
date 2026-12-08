package automation

import (
	"os"
	"strings"
	"time"
)

// NewToggledCadencePreviewer gates optional Personal Agents cadence worker
// execution strictly behind an explicit opt-in toggle (`enabled` or
// OTTO_PERSONAL_AGENTS_CADENCE_WORKER=1). When disabled or when versionDir is
// empty or missing, it returns nil so scheduled HTTP executes native
// PreviewTaskFireTimes directly with instant compatibility rollback.
func NewToggledCadencePreviewer(enabled bool, versionDir string, timeout time.Duration) CadencePreviewFunc {
	if !enabled {
		return nil
	}
	dir := strings.TrimSpace(versionDir)
	if dir == "" {
		return nil
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	return NewValidatedPackageCadencePreviewer(dir, timeout)
}
