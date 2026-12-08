package contextengine

import (
	"errors"
	"io"
	"os"
	"otto/internal/transcript"
	"sort"
	"strings"
	"sync"
)

// A single source-equivalent process-wide mutex covers provider ownership
// read/modify/write across explicit install and uninstall operations.
var userSkillManifestEdits sync.Mutex

func userSkillSafeComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}
func userSkillManifest(dir string) ([]string, error) {
	names, e := ReadManifestChecked(dir)
	if e != nil {
		var path *os.PathError
		if !errors.As(e, &path) {
			return nil, invalidData(e.Error())
		}
	}
	return names, e
}

// InstallUserSkillsIntoDirs is the source explicit-root provider mirror. It
// preserves unowned trees and every symlink, including dangling symlinks.
func InstallUserSkillsIntoDirs(dirs []string, name, src string) ([]string, error) {
	if !userSkillSafeComponent(name) {
		return nil, invalid("unsafe skill name")
	}
	userSkillManifestEdits.Lock()
	defer userSkillManifestEdits.Unlock()
	userOwned := []string{}
	for _, dir := range dirs {
		dest := transcript.JoinPath(dir, name)
		info, e := os.Lstat(dest)
		if e != nil && !os.IsNotExist(e) {
			return nil, e
		}
		newlyCreated := os.IsNotExist(e)
		if e == nil {
			names, e := userSkillManifest(dir)
			if e != nil {
				return nil, e
			}
			owned := false
			for _, n := range names {
				owned = owned || n == name
			}
			if !owned || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				userOwned = append(userOwned, dir)
				continue
			}
			if e = os.RemoveAll(dest); e != nil {
				return nil, e
			}
		}
		result := func() error {
			if e := copyUserSkillTree(src, dest); e != nil {
				return e
			}
			names, e := userSkillManifest(dir)
			if e != nil {
				return e
			}
			for _, n := range names {
				if n == name {
					return nil
				}
			}
			names = append(names, name)
			sort.Strings(names)
			return WriteManifest(dir, names)
		}()
		if result != nil {
			if newlyCreated {
				_ = os.RemoveAll(dest)
			}
			return nil, result
		}
	}
	return userOwned, nil
}

// UninstallUserSkillsFromDirs removes only manifest-owned entries and shares
// the install mutex so concurrent requests cannot lose an ownership entry.
func UninstallUserSkillsFromDirs(dirs []string, name string) error {
	if !userSkillSafeComponent(name) {
		return invalid("unsafe skill name")
	}
	userSkillManifestEdits.Lock()
	defer userSkillManifestEdits.Unlock()
	for _, dir := range dirs {
		names, e := userSkillManifest(dir)
		if e != nil {
			return e
		}
		owned := false
		for _, n := range names {
			owned = owned || n == name
		}
		if !owned {
			continue
		}
		if e = os.RemoveAll(transcript.JoinPath(dir, name)); e != nil {
			return e
		}
		kept := []string{}
		for _, n := range names {
			if n != name {
				kept = append(kept, n)
			}
		}
		if e = WriteManifest(dir, kept); e != nil {
			return e
		}
	}
	return nil
}
func copyUserSkillTree(src, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return e
	}
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	entries, e := f.ReadDir(-1)
	f.Close()
	if e != nil {
		return e
	}
	for _, entry := range entries {
		from, to := transcript.JoinPath(src, entry.Name()), transcript.JoinPath(dest, entry.Name())
		if entry.IsDir() {
			if e = copyUserSkillTree(from, to); e != nil {
				return e
			}
			continue
		}
		in, e := os.Open(from)
		if e != nil {
			return e
		}
		info, e := in.Stat()
		if e != nil {
			in.Close()
			return e
		}
		out, e := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if e != nil {
			in.Close()
			return e
		}
		_, e = io.Copy(out, in)
		in.Close()
		if e == nil {
			e = out.Chmod(info.Mode().Perm())
		}
		closeErr := out.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
