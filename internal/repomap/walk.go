package repomap

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

type ignoreLayer struct {
	base                   string
	rewriteFrom, rewriteTo string
	ignore, git, exclude   []ignorePattern
	hasGit                 bool
}

func readPatterns(path string) []ignorePattern {
	data, e := os.ReadFile(path)
	if e != nil {
		return nil
	}
	var patterns []ignorePattern
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if p, ok := literalIgnore(line); ok {
			patterns = append(patterns, p)
			continue
		}
		if p, ok := compileIgnore(line); ok {
			patterns = append(patterns, p)
		}
	}
	return patterns
}
func firstLine(path string) (string, bool) {
	data, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(data) {
		return "", false
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSuffix(line, "\r"), true
}

// Source's worktree info/exclude resolver uses the gitdir's commondir; malformed
// pointers are ignored, rather than asking git or launching a subprocess.
func gitExclude(dir string, meta os.FileInfo) string {
	git := filepath.Join(dir, ".git")
	if meta.IsDir() {
		return filepath.Join(git, "info", "exclude")
	}
	if !meta.Mode().IsRegular() {
		return ""
	}
	line, ok := firstLine(git)
	if !ok || !strings.HasPrefix(line, "gitdir: ") {
		return ""
	}
	real := strings.TrimPrefix(line, "gitdir: ")
	common, ok := firstLine(filepath.Join(real, "commondir"))
	if !ok {
		return ""
	}
	if strings.HasPrefix(common, ".") {
		common = filepath.Join(real, common)
	}
	return filepath.Join(common, "info", "exclude")
}
func loadLayer(dir string) ignoreLayer {
	l := ignoreLayer{base: dir, ignore: readPatterns(filepath.Join(dir, ".ignore")), git: readPatterns(filepath.Join(dir, ".gitignore"))}
	if meta, e := os.Lstat(filepath.Join(dir, ".git")); e == nil {
		l.hasGit = true
		if path := gitExclude(dir, meta); path != "" {
			l.exclude = readPatterns(path)
		}
	}
	return l
}

// Return 0/no rule, 1/ignore, or 2/explicit allow. The distinction matters:
// an explicit allow overrides default hidden-file exclusion.
func matchPatterns(patterns []ignorePattern, base, path string, isDir bool) int {
	relative := path
	if rel, e := filepath.Rel(base, path); e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		relative = rel
	}
	relative = strings.TrimPrefix(filepath.ToSlash(relative), "./")
	var target string
	targetReady := false
	for i := len(patterns) - 1; i >= 0; i-- {
		p := patterns[i]
		if p.dirOnly && !isDir {
			continue
		}
		matched := relative == p.literal
		if p.literal == "" {
			if !targetReady {
				target = byteRunes(relative)
				targetReady = true
			}
			matched = p.regex.MatchString(target)
		}
		if matched {
			if p.allow {
				return 2
			}
			return 1
		}
	}
	return 0
}
func layerMatch(patterns []ignorePattern, l ignoreLayer, path string, isDir bool) int {
	if l.rewriteFrom != "" {
		if rel, e := filepath.Rel(l.rewriteFrom, path); e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			path = filepath.Join(l.rewriteTo, rel)
		}
	}
	return matchPatterns(patterns, l.base, path, isDir)
}
func ignored(layers []ignoreLayer, global []ignorePattern, globalBase, path string, isDir bool) bool {
	anyGit := false
	for _, l := range layers {
		anyGit = anyGit || l.hasGit
	}
	var ignore, git, exclude int
	sawGit := false
	for _, l := range layers {
		if ignore == 0 {
			ignore = layerMatch(l.ignore, l, path, isDir)
		}
		if anyGit && !sawGit {
			if git == 0 {
				git = layerMatch(l.git, l, path, isDir)
			}
			if exclude == 0 {
				exclude = layerMatch(l.exclude, l, path, isDir)
			}
		}
		sawGit = sawGit || l.hasGit
	}
	for _, m := range []int{ignore, git, exclude} {
		if m != 0 {
			return m == 1
		}
	}
	if anyGit {
		if m := matchPatterns(global, globalBase, path, isDir); m != 0 {
			return m == 1
		}
	}
	return strings.HasPrefix(filepath.Base(path), ".")
}

var excludesRE = regexp.MustCompile(`(?im)^\s*excludesfile\s*=\s*"?\s*(\S+?)\s*"?\s*$`)

func globalPatterns() ([]ignorePattern, string) {
	home, _ := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" && home != "" {
		xdg = filepath.Join(home, ".config")
	}
	var configs []string
	if path := os.Getenv("GIT_CONFIG_GLOBAL"); path != "" {
		configs = append(configs, path)
	}
	if home != "" {
		configs = append(configs, filepath.Join(home, ".gitconfig"))
	}
	if xdg != "" {
		configs = append(configs, filepath.Join(xdg, "git", "config"))
	}
	system := os.Getenv("GIT_CONFIG_SYSTEM")
	if system == "" {
		system = "/etc/gitconfig"
	}
	configs = append(configs, system)
	path := ""
	for _, cfg := range configs {
		if data, e := os.ReadFile(cfg); e == nil {
			if match := excludesRE.FindSubmatch(data); len(match) > 1 && utf8.Valid(match[1]) {
				path = string(match[1])
				if home != "" {
					path = strings.ReplaceAll(path, "~", home)
				}
				break
			}
		}
	}
	if path == "" && xdg != "" {
		path = filepath.Join(xdg, "git", "ignore")
	}
	cwd, _ := os.Getwd()
	return readPatterns(path), cwd
}
func walkSources(root string, maxBytes uint64, alive func() bool, visit func(string) bool) {
	meta, e := os.Stat(root)
	if e != nil {
		return
	}
	abs, e := filepath.Abs(root)
	if e != nil {
		return
	}
	// ignore::Walk yields an explicit root file without add_parents. Do not
	// compile unrelated ancestor ignores before its first budgeted visit.
	if !meta.IsDir() {
		if meta.Mode().IsRegular() && uint64(meta.Size()) <= maxBytes && alive() {
			visit(abs)
		}
		return
	}
	global, globalBase := globalPatterns()
	dir := abs
	canonical := dir
	if resolved, e := filepath.EvalSymlinks(dir); e == nil {
		canonical = resolved
	}
	var parents []ignoreLayer
	for p := filepath.Dir(canonical); ; p = filepath.Dir(p) {
		layer := loadLayer(p)
		layer.rewriteFrom = dir
		layer.rewriteTo = canonical
		parents = append(parents, layer)
		if p == filepath.Dir(p) {
			break
		}
	}
	var walk func(string, []ignoreLayer) bool
	walk = func(path string, ancestors []ignoreLayer) bool {
		if !alive() {
			return false
		}
		layer := loadLayer(path)
		layers := make([]ignoreLayer, 0, len(ancestors)+1)
		layers = append(layers, layer)
		layers = append(layers, ancestors...)
		directory, e := os.Open(path)
		if e != nil {
			return true
		}
		defer directory.Close()
		for {
			entries, readErr := directory.ReadDir(64)
			for _, entry := range entries {
				if !alive() {
					return false
				}
				if entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				child := filepath.Join(path, entry.Name())
				isDir := entry.IsDir()
				if ignored(layers, global, globalBase, child, isDir) {
					continue
				}
				if isDir {
					if !walk(child, layers) {
						return false
					}
					continue
				}
				info, e := entry.Info()
				if e != nil || !info.Mode().IsRegular() || uint64(info.Size()) > maxBytes {
					continue
				}
				if !visit(child) {
					return false
				}
			}
			if readErr != nil {
				return true
			}
		}
	}
	walk(abs, parents)
}
