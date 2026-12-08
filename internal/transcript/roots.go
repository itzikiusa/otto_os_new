package transcript

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const RootsEnvironment = "OTTO_TRANSCRIPT_ROOTS"

type RootKind string

const (
	RootDefault RootKind = "default"
	RootExtra   RootKind = "extra"
	RootAccount RootKind = "account"
)

type Root struct {
	Dir, Label string
	Kind       RootKind
}
type TranscriptRoots struct{ Claude, Codex []Root }
type RootsEnv struct {
	Explicit  string
	Isolated  bool
	CodexHome *string
}

// RootsEnvFromProcess captures configuration only; it performs no home scan.
func RootsEnvFromProcess() RootsEnv {
	e2e := strings.TrimSpace(os.Getenv("OTTO_E2E"))
	var codex *string
	if v := os.Getenv("CODEX_HOME"); v != "" {
		codex = &v
	}
	return RootsEnv{Explicit: os.Getenv(RootsEnvironment), Isolated: e2e == "1" || strings.EqualFold(e2e, "true"), CodexHome: codex}
}
func HomeDir() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	return "/"
}
func IsolatedDir(dataDir string) string { return JoinPath(dataDir, "e2e-transcripts") }
func EncodeCWD(cwd string) string {
	var out strings.Builder
	for _, c := range cwd {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			out.WriteRune(c)
		} else {
			out.WriteByte('-')
		}
	}
	return out.String()
}
func DefaultClaudeRoot(home string) string { return JoinPath(home, ".claude", "projects") }
func (e RootsEnv) DefaultCodexRoot(home string) string {
	if e.CodexHome != nil {
		return JoinPath(*e.CodexHome, "sessions")
	}
	return JoinPath(home, ".codex", "sessions")
}
func emptyRoots() TranscriptRoots { return TranscriptRoots{Claude: []Root{}, Codex: []Root{}} }
func pairRoots(claude, codex string) TranscriptRoots {
	return TranscriptRoots{Claude: []Root{{Dir: claude, Label: "claude", Kind: RootDefault}}, Codex: []Root{{Dir: codex, Label: "codex", Kind: RootDefault}}}
}
func (e RootsEnv) overridden(dataDir *string) *TranscriptRoots {
	if e.Explicit != "" {
		parts := []string{}
		for _, p := range strings.Split(e.Explicit, ":") {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) >= 2 {
			v := pairRoots(parts[0], parts[1])
			return &v
		}
	}
	if e.Isolated {
		v := emptyRoots()
		if dataDir != nil {
			base := IsolatedDir(*dataDir)
			c, x := JoinPath(base, "claude"), JoinPath(base, "codex")
			_ = os.MkdirAll(c, 0777)
			_ = os.MkdirAll(x, 0777)
			v = pairRoots(c, x)
		}
		return &v
	}
	return nil
}
func (e RootsEnv) defaults(home string, configDirs bool) TranscriptRoots {
	roots := pairRoots(DefaultClaudeRoot(home), e.DefaultCodexRoot(home))
	if configDirs {
		extras := []Root{}
		for _, dir := range readSubdirs(home) {
			name := filepath.Base(dir)
			projects := JoinPath(dir, "projects")
			if strings.HasPrefix(name, ".claude-") && isDir(projects) {
				extras = append(extras, Root{Dir: projects, Label: strings.TrimLeft(name, "."), Kind: RootExtra})
			}
		}
		sort.Slice(extras, func(i, j int) bool { return extras[i].Dir < extras[j].Dir })
		roots.Claude = append(roots.Claude, extras...)
	}
	roots.Claude = append(roots.Claude, Root{Dir: JoinPath(home, ".config", "claude", "projects"), Label: "claude", Kind: RootExtra})
	return roots
}
func (e RootsEnv) Discover(home, dataDir string) TranscriptRoots {
	if roots := e.overridden(&dataDir); roots != nil {
		return *roots
	}
	roots := e.defaults(home, true)
	accounts := readSubdirs(JoinPath(dataDir, "provider-accounts"))
	sort.Strings(accounts)
	for _, account := range accounts {
		projects, sessions := JoinPath(account, "projects"), JoinPath(account, "sessions")
		if isDir(projects) {
			roots.Claude = append(roots.Claude, Root{Dir: projects, Label: "claude", Kind: RootAccount})
		}
		if isDir(sessions) {
			roots.Codex = append(roots.Codex, Root{Dir: sessions, Label: "codex", Kind: RootAccount})
		}
	}
	roots.Claude = dedupRoots(roots.Claude)
	roots.Codex = dedupRoots(roots.Codex)
	return roots
}
func (e RootsEnv) ForSession(meta any, home string, accountsRoot, dataDir *string) TranscriptRoots {
	if roots := e.overridden(dataDir); roots != nil {
		return *roots
	}
	if id, ok := at(meta, "account_id").(string); ok {
		if accountsRoot == nil || !safeComponent(id) {
			return emptyRoots()
		}
		base := JoinPath(*accountsRoot, id)
		return TranscriptRoots{Claude: []Root{{Dir: JoinPath(base, "projects"), Label: "claude", Kind: RootAccount}}, Codex: []Root{{Dir: JoinPath(base, "sessions"), Label: "codex", Kind: RootAccount}}}
	}
	return e.defaults(home, false)
}
func (r TranscriptRoots) ClaudeDirs() []string {
	dirs := make([]string, 0, len(r.Claude))
	for _, root := range r.Claude {
		dirs = append(dirs, root.Dir)
	}
	return dirs
}
func (r TranscriptRoots) CodexDirs() []string {
	dirs := make([]string, 0, len(r.Codex))
	for _, root := range r.Codex {
		dirs = append(dirs, root.Dir)
	}
	return dirs
}
func (r TranscriptRoots) AllDirs() []string { return append(r.ClaudeDirs(), r.CodexDirs()...) }
func (r TranscriptRoots) ClaudeSessionFile(cwd, providerSessionID string) *string {
	var first *string
	for _, root := range r.Claude {
		path := JoinPath(root.Dir, EncodeCWD(cwd), providerSessionID+".jsonl")
		if first == nil {
			first = &path
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return &path
		}
	}
	return first
}
func (r TranscriptRoots) ClaudeRootOf(file string) *Root {
	for _, root := range r.Claude {
		if PathStartsWith(file, root.Dir) {
			return &root
		}
	}
	return nil
}
func dedupRoots(roots []Root) []Root {
	seen := map[string]bool{}
	out := []Root{}
	for _, root := range roots {
		if !seen[root.Dir] {
			seen[root.Dir] = true
			out = append(out, root)
		}
	}
	return out
}
func readSubdirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, entry := range entries {
		path := JoinPath(dir, entry.Name())
		if isDir(path) {
			out = append(out, path)
		}
	}
	return out
}
func isDir(path string) bool { stat, err := os.Stat(path); return err == nil && stat.IsDir() }
func safeComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}
