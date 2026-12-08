//go:build !unix

package sessiontranscripthttp

import "os"

func openArtifact(path string) (*os.File, error) { return os.Open(path) }
