package adoption

import (
	"context"
	"path/filepath"
)

// InitialCopiedDatabasePin exposes only the selected copied generation's
// immutable database identity to trusted Go qualification. It is unavailable
// after the import begins: DATA_READY/committed boots never replay old auth.
func (p *Prepared) InitialCopiedDatabasePin(ctx context.Context) (PinnedFile, error) {
	if p == nil || ctx == nil {
		return PinnedFile{}, errRecovery
	}
	unlock, err := p.lockJournal(ctx)
	if err != nil {
		return PinnedFile{}, err
	}
	defer unlock()
	if p.journal.Phase != "prepared" {
		return PinnedFile{}, errRecovery
	}
	sha := p.receipt.InitialProfile["otto.db"]
	if !digestPattern.MatchString(sha) {
		return PinnedFile{}, errRecovery
	}
	if err := p.checkIdentity(); err != nil {
		return PinnedFile{}, err
	}
	return PinnedFile{Path: filepath.Join(p.ProfileDirectory(), "otto.db"), SHA256: sha}, nil
}
