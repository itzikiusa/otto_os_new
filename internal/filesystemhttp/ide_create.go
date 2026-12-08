package filesystemhttp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sandbox"
	"otto/internal/secretpaths"
)

func (h *handler) createIDEEntry(ctx context.Context, user identity.User, root, selectedRoot, rawPath string, folder bool) (string, error) {
	project, err := h.openIDEProject(ctx, user, root, true)
	if err != nil {
		return "", err
	}
	defer project.dir.Close()
	if project.path != selectedRoot {
		return "", core.Error{Kind: core.Conflict, Detail: "workspace root changed before create"}
	}

	label := "new file"
	if folder {
		label = "new folder"
	}
	entry, err := h.resolveIDEEntry(project, user, rawPath, label, true)
	if err != nil {
		return "", err
	}
	guard, err := ideWrites.Lock(ctx, entry.path)
	if err != nil {
		return "", checkCancel(ctx)
	}
	defer guard.Close()
	dir, err := openIDEEntryDirectory(ctx, project, entry.directory, true)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	if err := checkCancel(ctx); err != nil {
		return "", err
	}
	if folder {
		return mkdirIDEEntry(ctx, dir, entry.directory, entry.name, entry.path)
	}
	if err := requireIDEWritableDir(dir, entry.directory); err != nil {
		return "", err
	}

	// The installed editor supplies any starter template in a subsequent PUT
	// guarded by the SHA-256 of this empty file. O_EXCL also protects an existing
	// file or dangling link from a competing New File.
	file, err := dir.OpenFile(entry.name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if errors.Is(err, os.ErrExist) {
		return "", core.Error{Kind: core.Conflict, Detail: "'" + entry.path + "' already exists"}
	}
	if err != nil {
		return "", filesystemError("create file", entry.path, err)
	}
	if err = file.Close(); err != nil {
		return "", filesystemError("close new file", entry.path, err)
	}
	return entry.path, nil
}

type ideMutationEntry struct {
	directory string
	name      string
	path      string
}

func (h *handler) resolveIDEEntry(project rootedIDEProject, user identity.User, rawPath, label string, createParents bool) (ideMutationEntry, error) {
	path, err := h.ideLocalPath(rawPath)
	if err != nil {
		return ideMutationEntry{}, err
	}
	if path == "" || path == "." || strings.ContainsRune(path, 0) {
		return ideMutationEntry{}, invalid("invalid " + label + " path")
	}
	if !filepath.IsAbs(path) {
		// Do not clean away a symbolic-link/parent sequence before resolving it.
		path = strings.TrimRight(project.path, "/") + "/" + path
	}
	if !createParents && strings.TrimRight(path, "/") == project.path {
		return ideMutationEntry{}, forbidden("cannot rename workspace root")
	}
	parent, name := filepath.Split(strings.TrimRight(path, "/"))
	if name == "" || name == "." || name == ".." || path == project.path {
		return ideMutationEntry{}, invalid("invalid " + label + " name")
	}
	directory, err := canonicalIDE(parent)
	if err != nil {
		if !createParents || !errors.Is(err, os.ErrNotExist) {
			return ideMutationEntry{}, filesystemError("resolve file directory", parent, err)
		}
		prospective := secretpaths.CanonicalizeProspective(parent)
		if prospective == nil {
			return ideMutationEntry{}, invalid("invalid " + label + " directory")
		}
		directory = fold(*prospective)
	}
	if !within(directory, project.path) {
		return ideMutationEntry{}, forbidden("file path escapes workspace root")
	}
	resolved := filepath.Join(directory, name)
	insideScratch, _ := h.o.Scratches.RootAccess(user, resolved)
	if !insideScratch {
		// Reserve the configured Scratch home before its first use, even
		// from an ordinary workspace that covers its parent.
		home := secretpaths.CanonicalizeProspective(h.o.Scratches.home)
		insideScratch = home != nil && within(resolved, fold(*home))
	}
	if insideScratch {
		return ideMutationEntry{}, core.Error{Kind: core.NotFound, Detail: "no such local IDE mutation route"}
	}
	if !user.IsRoot {
		if project.protected.InProtectedDir(resolved) || project.protected.IsDeniedFile(resolved) {
			return ideMutationEntry{}, forbidden("file path holds protected credentials or Otto state; access denied")
		}
		if sandbox.IsProjectControlPath(resolved) {
			return ideMutationEntry{}, forbidden("only the root user can change git or agent control paths")
		}
	}
	return ideMutationEntry{directory: directory, name: name, path: resolved}, nil
}

func mkdirIDEEntry(ctx context.Context, dir *os.Root, directory, name, path string) (string, error) {
	exists, err := existingIDEFolder(dir, name, path)
	if err != nil {
		return "", err
	}
	if exists {
		return path, nil
	}
	if err := requireIDEWritableDir(dir, directory); err != nil {
		return "", err
	}
	if err := checkCancel(ctx); err != nil {
		return "", err
	}
	// The process umask filters the mode. Mkdir preserves any entry
	// independently published after the initial check.
	err = dir.Mkdir(name, 0777)
	if err == nil {
		return path, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return "", filesystemError("create directory", path, err)
	}
	exists, err = existingIDEFolder(dir, name, path)
	if err != nil {
		return "", err
	}
	if exists {
		return path, nil
	}
	return "", core.Error{Kind: core.Conflict, Detail: "folder '" + path + "' changed before create"}
}

func existingIDEFolder(dir *os.Root, name, path string) (bool, error) {
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, filesystemError("stat folder", path, err)
	}
	if !info.IsDir() {
		return false, core.Error{Kind: core.Conflict, Detail: "'" + path + "' already exists"}
	}
	return true, nil
}

func requireIDEWritableDir(dir *os.Root, path string) error {
	info, err := dir.Stat(".")
	if err != nil {
		return filesystemError("stat file directory", path, err)
	}
	if info.Mode().Perm()&0222 == 0 {
		return forbidden("file directory is read-only")
	}
	return nil
}

// Walk the already-authorized canonical directory through acquired handles.
// A parent symlink introduced after resolution never becomes a writable parent.
func openIDEEntryDirectory(ctx context.Context, project rootedIDEProject, directory string, createParents bool) (*os.Root, error) {
	rel, err := filepath.Rel(project.path, directory)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, invalid("invalid workspace-relative file path")
	}
	current, err := project.dir.OpenRoot(".")
	if err != nil {
		return nil, filesystemError("open file directory", project.path, err)
	}
	if rel == "." {
		return current, nil
	}

	parent := project.path
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		next, err := openIDEEntryChild(ctx, current, parent, name, createParents)
		current.Close()
		if err != nil {
			return nil, err
		}
		current, parent = next, filepath.Join(parent, name)
	}
	return current, nil
}

func openIDEEntryChild(ctx context.Context, dir *os.Root, parent, name string, create bool) (*os.Root, error) {
	path := filepath.Join(parent, name)
	before, err := dir.Lstat(name)
	if create && errors.Is(err, os.ErrNotExist) {
		if err := checkCancel(ctx); err != nil {
			return nil, err
		}
		if err := requireIDEWritableDir(dir, parent); err != nil {
			return nil, err
		}
		if err = dir.Mkdir(name, 0777); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, filesystemError("create parent directory", path, err)
		}
		before, err = dir.Lstat(name)
	}
	if err != nil {
		return nil, filesystemError("stat file directory", path, err)
	}
	if before.Mode()&os.ModeSymlink != 0 {
		return nil, forbidden("file directory changed before open")
	}
	if !before.IsDir() {
		return nil, invalid("file parent is not a directory: " + path)
	}
	next, err := dir.OpenRoot(name)
	if err != nil {
		return nil, filesystemError("open file directory", path, err)
	}
	opened, openedErr := next.Stat(".")
	current, currentErr := dir.Lstat(name)
	if openedErr != nil || currentErr != nil || !os.SameFile(before, opened) || !os.SameFile(before, current) {
		next.Close()
		return nil, forbidden("file directory changed before open")
	}
	return next, nil
}
