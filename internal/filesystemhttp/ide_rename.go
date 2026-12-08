package filesystemhttp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"otto/internal/core"
	"otto/internal/fsio"
	"otto/internal/identity"
)

func (h *handler) renameIDEFile(ctx context.Context, user identity.User, root, selectedRoot, rawSource, rawDestination string, history bool, days int) (string, error) {
	project, err := h.openIDEProject(ctx, user, root, true)
	if err != nil {
		return "", err
	}
	defer project.dir.Close()
	if project.path != selectedRoot {
		return "", core.Error{Kind: core.Conflict, Detail: "workspace root changed before rename"}
	}

	source, err := h.resolveIDEEntry(project, user, rawSource, "rename", false)
	if err != nil {
		return "", err
	}
	destination, err := h.resolveIDEEntry(project, user, rawDestination, "rename", false)
	if err != nil {
		return "", err
	}
	if source.directory != destination.directory {
		return "", invalid("local file rename requires the same directory")
	}
	dir, err := openIDEEntryDirectory(ctx, project, source.directory, false)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	before, err := dir.Lstat(source.name)
	if err != nil {
		return "", filesystemError("stat rename source", source.path, err)
	}
	if !before.Mode().IsRegular() {
		return "", invalid("rename source is not a regular file: " + source.path)
	}

	// Match the Save lock key even when a case variant spells this entry. All
	// mutation syscalls still use the rooted parent and the two admitted leaves.
	lockSource, err := canonicalIDE(source.path)
	if err != nil || filepath.Dir(lockSource) != source.directory {
		return "", ideRenameConflict(source.path)
	}
	first, second := lockSource, destination.path
	if second < first {
		first, second = second, first
	}
	firstGuard, err := ideWrites.Lock(ctx, first)
	if err != nil {
		return "", checkCancel(ctx)
	}
	defer firstGuard.Close()
	if second != first {
		secondGuard, err := ideWrites.Lock(ctx, second)
		if err != nil {
			return "", checkCancel(ctx)
		}
		defer secondGuard.Close()
	}

	if err := requireIDEWritableDir(dir, source.directory); err != nil {
		return "", err
	}
	parent, err := dir.Open(".")
	if err != nil {
		return "", filesystemError("open rename directory", source.directory, err)
	}
	defer parent.Close()
	connection, err := parent.SyscallConn()
	if err != nil {
		return "", filesystemError("get rename directory handle", source.directory, err)
	}
	lockedSource, err := canonicalIDE(source.path)
	if err != nil || lockedSource != lockSource {
		return "", ideRenameConflict(source.path)
	}
	current, err := dir.Lstat(source.name)
	if err != nil || !current.Mode().IsRegular() || !fsio.SameFileVersion(before, current) {
		return "", ideRenameConflict(source.path)
	}
	if source.name != destination.name {
		destinationInfo, err := dir.Lstat(destination.name)
		caseOnly := false
		if err == nil {
			canonical, resolveErr := canonicalIDE(destination.path)
			caseOnly = strings.EqualFold(source.name, destination.name) &&
				os.SameFile(current, destinationInfo) && resolveErr == nil && canonical == lockSource
			if !caseOnly {
				return "", ideRenameOccupied(destination.path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", filesystemError("stat rename destination", destination.path, err)
		}
		if err := checkCancel(ctx); err != nil {
			return "", err
		}
		var renameErr error
		var rollbackErr error
		var temp string
		if caseOnly {
			temp = ".otto-rename-" + core.NewID()
		}
		if err := connection.Control(func(fd uintptr) {
			move := func(from, to string) error {
				return renameIDEFileNoReplace(int(fd), from, int(fd), to)
			}
			if !caseOnly {
				renameErr = move(source.name, destination.name)
				return
			}
			// An existing spelling of the same entry requires two exclusive
			// moves on case-insensitive volumes. Never overwrite during rollback.
			if renameErr = move(source.name, temp); renameErr != nil {
				return
			}
			if renameErr = move(temp, destination.name); renameErr != nil {
				rollbackErr = move(temp, source.name)
			}
		}); err != nil {
			return "", filesystemError("use rename directory handle", source.directory, err)
		}
		if rollbackErr != nil {
			return "", core.Error{Kind: core.Internal, Detail: renameErr.Error() + "; rename rollback failed: " + rollbackErr.Error() + "; source retained at " + filepath.Join(source.directory, temp)}
		}
		if renameErr != nil {
			return "", mapIDERenameError(dir, source, destination, renameErr)
		}
	} else if err := checkCancel(ctx); err != nil {
		return "", err
	}
	if history {
		if data, ok := scratchSnapshot(dir, destination.name, current); ok {
			h.o.Scratches.recordHistory(project.protected, project.path, destination.path, data, "renamed", "Renamed", false, days)
		}
	}
	return destination.path, nil
}

func mapIDERenameError(dir *os.Root, source, destination ideMutationEntry, err error) error {
	switch {
	case errors.Is(err, os.ErrExist):
		return ideRenameOccupied(destination.path)
	case errors.Is(err, os.ErrNotExist):
		return ideRenameConflict(source.path)
	case errors.Is(err, syscall.ELOOP):
		if _, statErr := dir.Lstat(destination.name); statErr == nil {
			return ideRenameOccupied(destination.path)
		}
		return ideRenameConflict(source.path)
	case errors.Is(err, errors.ErrUnsupported), errors.Is(err, syscall.ENOSYS),
		errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EINVAL),
		errors.Is(err, syscall.EXDEV):
		return invalid("atomic no-replace rename is unavailable for this filesystem")
	default:
		return filesystemError("rename file", source.path, err)
	}
}

func ideRenameOccupied(path string) error {
	return core.Error{Kind: core.Conflict, Detail: "'" + path + "' already exists"}
}

func ideRenameConflict(path string) error {
	return core.Error{Kind: core.Conflict, Detail: "file '" + path + "' changed on disk before rename"}
}
