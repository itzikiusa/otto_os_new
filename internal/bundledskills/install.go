package bundledskills

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/skills"
	"otto/internal/transcript"
	"strings"
	"syscall"
)

func safeComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}
func exists(p string) bool { _, e := os.Stat(p); return e == nil }
func ioDisplay(e error) string {
	var n syscall.Errno
	if errors.As(e, &n) {
		s := n.Error()
		if len(s) > 0 {
			s = strings.ToUpper(s[:1]) + s[1:]
		}
		return fmt.Sprintf("%s (os error %d)", s, n)
	}
	return e.Error()
}
func internal(prefix string, e error) error {
	return core.Error{Kind: core.Internal, Detail: prefix + ": " + ioDisplay(e)}
}

// InstallInto is the source library-only clean overwrite primitive. Consent,
// backups and provider mirroring belong to the explicit higher-level methods.
func InstallInto(library *contextengine.Library, name string) (bool, error) {
	if !safeComponent(name) {
		return false, nil
	}
	tree, ok := skills.BundledTree(name)
	if !ok {
		return false, nil
	}
	dest := transcript.JoinPath(library.Root, "skills", name)
	if exists(dest) {
		if e := os.RemoveAll(dest); e != nil {
			return false, e
		}
	}
	return true, seedTree(tree, ".", dest)
}
func seedTree(tree fs.FS, src, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return e
	}
	a, e := fs.ReadDir(tree, src)
	if e != nil {
		return e
	}
	for _, v := range a {
		if v.IsDir() {
			continue
		}
		p := v.Name()
		if src != "." {
			p = src + "/" + v.Name()
		}
		b, e := fs.ReadFile(tree, p)
		if e != nil {
			return e
		}
		out := transcript.JoinPath(dest, v.Name())
		if e = os.WriteFile(out, b, 0666); e != nil {
			return e
		}
		if strings.HasSuffix(v.Name(), ".sh") {
			if e = os.Chmod(out, 0755); e != nil {
				return e
			}
		}
	}
	for _, v := range a {
		if v.IsDir() {
			p := v.Name()
			if src != "." {
				p = src + "/" + v.Name()
			}
			if e = seedTree(tree, p, transcript.JoinPath(dest, v.Name())); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *Service) Install(name string, backup bool) (InstallResult, error) {
	out := InstallResult{Name: name, UserOwned: []string{}}
	if !safeComponent(name) {
		return out, nil
	}
	dest := transcript.JoinPath(s.library.Root, "skills", name)
	if backup && exists(dest) {
		p, e := backupDir(s.library.Root, name)
		if e != nil {
			return out, internal("reserve backup directory", e)
		}
		if e = copyTree(dest, p); e != nil {
			return out, internal("back up skill '"+name+"'", e)
		}
		out.BackupPath = &p
		out.BackedUp = true
		pruneBackups(s.library.Root, name, contextengine.SkillBackupsKept)
	}
	ok, e := InstallInto(s.library, name)
	if e != nil {
		return InstallResult{}, internal("install skill '"+name+"'", e)
	}
	out.Installed = ok
	if ok {
		dirs, e := contextengine.InstallUserSkillsIntoDirs(s.providers, name, dest)
		if e != nil {
			return InstallResult{}, internal("materialize user-level skill '"+name+"'", e)
		}
		for _, d := range dirs {
			out.UserOwned = append(out.UserOwned, transcript.JoinPath(d, name))
		}
	}
	return out, nil
}
func (s *Service) InstallAll(category *string, backup, force bool) InstallAllResult {
	out := InstallAllResult{Installed: []string{}, BackedUp: []string{}, Skipped: []string{}, Failed: []InstallFailure{}, UserOwned: []string{}}
	for _, b := range skills.ListBundled() {
		if category != nil && b.Category != *category {
			continue
		}
		st := State(s.library, b.Name)
		if st != nil && st.Kind == "up_to_date" {
			dirs, e := contextengine.InstallUserSkillsIntoDirs(s.providers, b.Name, transcript.JoinPath(s.library.Root, "skills", b.Name))
			if e != nil {
				out.Failed = append(out.Failed, InstallFailure{b.Name, "materialize user-level skill: " + ioDisplay(e)})
			} else {
				for _, d := range dirs {
					out.UserOwned = append(out.UserOwned, transcript.JoinPath(d, b.Name))
				}
				out.Skipped = append(out.Skipped, b.Name)
			}
			continue
		}
		if st != nil && st.Kind == "ahead" && !force {
			out.Skipped = append(out.Skipped, b.Name)
			continue
		}
		r, e := s.Install(b.Name, backup)
		if e != nil {
			out.Failed = append(out.Failed, InstallFailure{b.Name, e.Error()})
			continue
		}
		out.UserOwned = append(out.UserOwned, r.UserOwned...)
		if r.Installed {
			out.Installed = append(out.Installed, r.Name)
		}
		if r.BackedUp {
			out.BackedUp = append(out.BackedUp, r.Name)
		}
	}
	return out
}
func backupDir(root, name string) (string, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	path, err := contextengine.ReserveSkillBackup(dir, name)
	if err != nil {
		return "", err
	}
	return transcript.JoinPath(root, path), nil
}

func pruneBackups(root, name string, keep int) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return
	}
	defer dir.Close()
	contextengine.PruneSkillBackups(dir, name, keep)
}

// copyTree preserves std::fs::copy's source permissions and its treatment of
// file symlinks. It deliberately adds no source-unrequested path confinement.
func copyTree(src, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return e
	}
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	a, e := f.ReadDir(-1)
	f.Close()
	if e != nil {
		return e
	}
	for _, v := range a {
		from, to := transcript.JoinPath(src, v.Name()), transcript.JoinPath(dest, v.Name())
		if v.IsDir() {
			if e = copyTree(from, to); e != nil {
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
		ce := out.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	return nil
}
