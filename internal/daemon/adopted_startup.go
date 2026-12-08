package daemon

import (
	"context"
	"errors"
	"os"
	"otto/internal/adoption"
)

// The core daemon accepts only a domain-minted Go ticket. It does not infer
// startup authority from JSON, a marker, a path selector or a desktop callback.
func validateAdoptedStartup(ctx context.Context, dataDir string, admission *adoption.StartupAdmission) error {
	marker := "OTTO_MIGRATION_ADOPTED_PROFILE"
	if dataDir != "" {
		marker = dataDir + string(os.PathSeparator) + marker
	}
	_, err := os.Lstat(marker)
	if os.IsNotExist(err) && admission == nil {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if admission == nil {
		return errors.New("adopted profile requires qualified selected startup admission")
	}
	return admission.ValidateProfile(ctx, dataDir)
}
