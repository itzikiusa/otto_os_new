//go:build !darwin && !linux

package vault

func writtenMetadata(int, string, string) (int64, int64, error) { return 0, 0, unsupportedFiles() }

func moveAbsoluteNoReplace(string, string) error { return unsupportedFiles() }
