package sessionmcp

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var launcherArtifacts = []string{".mcp.json", ".agents/mcp_config.json", ".grok/config.toml"}

// Called under the process-wide raw-cwd reconciliation lock. This only writes
// the repository's local exclude file; tracked .gitignore files stay untouched.
func excludeLauncherArtifacts(cwd string) {
	canonical, e := filepath.EvalSymlinks(cwd)
	if e != nil {
		return
	}
	canonical, e = filepath.Abs(canonical)
	if e != nil {
		return
	}
	top := canonical
	var gitdir string
	for {
		path := filepath.Join(top, ".git")
		st, e := os.Stat(path)
		if e == nil {
			if st.IsDir() {
				gitdir = path
			} else {
				b, e := os.ReadFile(path)
				if e != nil || !utf8.Valid(b) {
					return
				}
				for _, line := range strings.Split(string(b), "\n") {
					if v, ok := strings.CutPrefix(line, "gitdir:"); ok {
						gitdir = strings.TrimSpace(v)
						if !filepath.IsAbs(gitdir) {
							gitdir = filepath.Join(top, gitdir)
						}
						break
					}
				}
			}
			break
		}
		parent := filepath.Dir(top)
		if parent == top {
			return
		}
		top = parent
	}
	if gitdir == "" {
		return
	}
	common := gitdir
	if b, e := os.ReadFile(filepath.Join(gitdir, "commondir")); e == nil && utf8.Valid(b) {
		common = strings.TrimSpace(string(b))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
	}
	path := filepath.Join(common, "info", "exclude")
	b, e := os.ReadFile(path)
	if (e != nil && !os.IsNotExist(e)) || !utf8.Valid(b) {
		return
	}
	rel, e := filepath.Rel(top, canonical)
	if e != nil {
		return
	}
	existing := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		existing[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, artifact := range launcherArtifacts {
		p := "/"
		if rel != "." {
			p += filepath.ToSlash(rel) + "/"
		}
		p += artifact
		if !existing[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return
	}
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0666)
	if e != nil {
		return
	}
	defer f.Close()
	if len(b) > 0 && b[len(b)-1] != '\n' {
		_, _ = f.WriteString("\n")
	}
	_, _ = f.WriteString("# Otto MCP launchers (runtime state; never commit)\n" + strings.Join(missing, "\n") + "\n")
}
