//go:build !darwin

package main

import "errors"

func nativeExportCloneFile(source, target string) error {
	return errors.New("native export APFS clone unavailable")
}
func nativeExportRenameExclusive(source, target string) error {
	return errors.New("native export exclusive native install unavailable")
}
