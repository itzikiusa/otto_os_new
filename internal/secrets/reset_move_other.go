//go:build !darwin && !linux

package secrets

import "errors"

func moveUnreadableNoReplace(string, string) error { return errors.ErrUnsupported }
