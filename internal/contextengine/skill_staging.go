package contextengine

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"strings"

	"otto/internal/skills"
	"otto/internal/transcript"
)

// StagedSkillPackages records both complete package views and their neutral
// manifests. Roots and provider home are captured by the owning runtime.
type StagedSkillPackages struct {
	Root  string
	Files map[string][]string
}

// StageSkillPackagesAt is the shared source skill_staging operation. It refreshes
// selected packages cleanly, retaining successful packages when another fails.
// home is the operator HOME captured by the host; an empty value disables that
// fallback rather than reading this process's ambient profile.
func StageSkillPackagesAt(library *Library, names []string, bundle, home string) *StagedSkillPackages {
	var capturedHome *string
	if home != "" {
		capturedHome = &home
	}
	return StageSkillPackagesAtWithHome(library, names, bundle, capturedHome)
}

// StageSkillPackagesAtWithHome preserves source var_os(HOME) presence: nil is
// unset, while a present empty value selects relative .claude/skills. No ambient
// environment is read. The string wrapper retains its empty-as-unset contract.
func StageSkillPackagesAtWithHome(library *Library, names []string, bundle string, capturedHome *string) *StagedSkillPackages {
	neutralRoot := transcript.JoinPath(bundle, "skills")
	claudeRoot := transcript.JoinPath(bundle, ".claude", "skills")
	files := map[string][]string{}
	seen := map[string]bool{}
	for _, name := range names {
		if !IsSafeSkillPackageName(name) || seen[name] {
			continue
		}
		seen[name] = true
		source := ""
		if library != nil {
			if md, ok := library.SkillPath(name); ok {
				if parent := transcript.ParentPath(md); parent != nil {
					if info, e := os.Stat(*parent); e == nil && info.IsDir() {
						source = *parent
					}
				}
			}
		}
		if source == "" && capturedHome != nil {
			candidate := transcript.JoinPath(*capturedHome, ".claude/skills", name)
			if info, e := os.Stat(candidate); e == nil && info.IsDir() {
				source = candidate
			}
		}
		neutral := transcript.JoinPath(neutralRoot, name)
		if e := removeStagedPackagePath(neutral); e != nil {
			slog.Warn("stage_skill_packages: neutral cleanup failed", "skill", name, "error", e)
			continue
		}
		var copied bool
		var e error
		if source != "" {
			e = copyStagedSkillTree(source, neutral)
			copied = e == nil
		} else {
			copied, e = skills.CopyBundledInto(name, neutral)
		}
		if e != nil || !copied {
			_ = removeStagedPackagePath(neutral)
			if e != nil {
				slog.Warn("stage_skill_packages: copy failed", "skill", name, "error", e)
			}
			continue
		}
		claude := transcript.JoinPath(claudeRoot, name)
		if e = removeStagedPackagePath(claude); e != nil {
			_ = removeStagedPackagePath(neutral)
			slog.Warn("stage_skill_packages: claude cleanup failed", "skill", name, "error", e)
			continue
		}
		if e = copyStagedSkillTree(neutral, claude); e != nil {
			_ = removeStagedPackagePath(neutral)
			_ = removeStagedPackagePath(claude)
			slog.Warn("stage_skill_packages: claude view failed", "skill", name, "error", e)
			continue
		}
		paths := []string{}
		collectStagedPackageFiles(neutral, "", &paths)
		sort.Strings(paths)
		unique := paths[:0]
		for _, p := range paths {
			if len(unique) == 0 || p != unique[len(unique)-1] {
				unique = append(unique, p)
			}
		}
		files[name] = unique
	}
	if len(files) == 0 {
		return nil
	}
	return &StagedSkillPackages{Root: transcript.LossyUTF8([]byte(bundle)), Files: files}
}

func IsSafeSkillPackageName(name string) bool { return safeName(name) }

func removeStagedPackagePath(path string) error {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return fmt.Errorf("inspect %s: %w", path, e)
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		e = os.RemoveAll(path)
	} else {
		e = os.Remove(path)
	}
	if e != nil {
		return fmt.Errorf("remove %s: %w", path, e)
	}
	return nil
}

// Ordinary source symlinks are followed by the source copy_dir operation.
// Only the three source VCS/build names are skipped; support assets remain.
func copyStagedSkillTree(source, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return fmt.Errorf("mkdir %s: %w", dest, e)
	}
	entries, e := os.ReadDir(source)
	if e != nil {
		return fmt.Errorf("read %s: %w", source, e)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" || name == "node_modules" || name == "target" {
			continue
		}
		from, to := transcript.JoinPath(source, name), transcript.JoinPath(dest, name)
		info, e := os.Stat(from)
		if e != nil {
			return fmt.Errorf("copy %s: %w", from, e)
		}
		if info.IsDir() {
			if e = copyStagedSkillTree(from, to); e != nil {
				return e
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("copy %s: source is not a regular file", from)
		}
		in, e := os.Open(from)
		if e != nil {
			return fmt.Errorf("copy %s: %w", from, e)
		}
		out, e := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
		if e != nil {
			_ = in.Close()
			return fmt.Errorf("copy %s: %w", from, e)
		}
		_, copyErr := io.Copy(out, in)
		inErr, outErr := in.Close(), out.Close()
		for _, err := range []error{copyErr, inErr, outErr} {
			if err != nil {
				return fmt.Errorf("copy %s: %w", from, err)
			}
		}
		if e = os.Chmod(to, info.Mode().Perm()); e != nil {
			return fmt.Errorf("copy %s: %w", from, e)
		}
	}
	return nil
}
func collectStagedPackageFiles(dir, relative string, out *[]string) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		path := transcript.JoinPath(dir, entry.Name())
		rel := transcript.JoinPath(relative, entry.Name())
		if entry.IsDir() {
			collectStagedPackageFiles(path, rel, out)
		} else if entry.Type().IsRegular() {
			*out = append(*out, strings.ReplaceAll(transcript.LossyUTF8([]byte(rel)), "\\", "/"))
		}
	}
}
