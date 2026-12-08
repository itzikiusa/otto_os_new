//go:build !darwin && !linux

package filesystemhttp

import "errors"

func renameIDEFileNoReplace(_ int, _ string, _ int, _ string) error {
	return errors.ErrUnsupported
}
