//go:build !darwin && !linux

package vault

func moveNoReplace(int, string, int, string) error { return unsupportedFiles() }
