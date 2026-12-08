//go:build !darwin && !linux

package vaultdocs

import "errors"

func moveDraftsNoReplace(from, to string) error {
	return errors.New("atomic no-replace move unavailable")
}
