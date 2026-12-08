//go:build !unix

package product

import "otto/internal/fsio"

func removeDeletionDirectory(path string) error { return fsio.RemoveDirAll(path) }
