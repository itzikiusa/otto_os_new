package filesystemhttp

import "golang.org/x/sys/unix"

func renameIDEFileNoReplace(sourceParent int, source string, destinationParent int, destination string) error {
	return unix.RenameatxNp(sourceParent, source, destinationParent, destination, unix.RENAME_EXCL|unix.RENAME_NOFOLLOW_ANY)
}
