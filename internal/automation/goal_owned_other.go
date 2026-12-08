//go:build !unix

package automation

import "os"

func writeGoalOwnedPlatform(path string, bytes []byte) error { return os.WriteFile(path, bytes, 0666) }
