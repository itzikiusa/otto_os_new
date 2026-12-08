package filesystemhttp

import "golang.org/x/sys/unix"

func renameIDEFileNoReplace(sourceParent int, source string, destinationParent int, destination string) error {
	return unix.Renameat2(sourceParent, source, destinationParent, destination, unix.RENAME_NOREPLACE)
}
