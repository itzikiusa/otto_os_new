// Package sandbox builds source Seatbelt profiles without launching processes.
// Reads remain global except explicit source carveouts. Callers decide whether
// confinement applies; Wrap itself always produces the sandbox-exec command.
package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"
)

type NetworkPolicy uint8

const (
	None NetworkPolicy = iota
	LoopbackOnly
	Full
)

type Policy struct {
	WritableRoots []string
	DenyRead      []string
	Network       NetworkPolicy
	// nil means source tool blanket lookup; nonnil empty means none.
	MachServices  []string
	TrailingRules []string
}

func ForAgent(cwd, home, dataDir string, extra []string, network NetworkPolicy) Policy {
	dataDir = canonicalizeLenient(dataDir)
	p := Policy{Network: network, MachServices: append([]string{}, agentMachServices...)}
	var reallow, cliRoots []string
	push := func(path string) {
		if path != "" {
			p.WritableRoots = append(p.WritableRoots, canonicalizeLenient(path))
		}
	}
	push(cwd)
	for _, e := range extra {
		e = canonicalizeLenient(e)
		if dataDir != "" && hasPrefix(e, dataDir) {
			reallow = append(reallow, e)
		} else {
			push(e)
		}
	}
	for _, path := range []string{os.TempDir(), "/tmp", "/private/tmp", "/private/var/folders"} {
		push(path)
	}
	if home != "" {
		for _, cli := range cliStateDirs {
			root := canonicalizeLenient(filepath.Join(home, cli.root))
			for _, d := range cli.dirs {
				push(filepath.Join(root, d))
			}
			cliRoots = append(cliRoots, root)
		}
		push(filepath.Join(home, ".config/configstore"))
		push(filepath.Join(home, "Library/Caches/claude-cli-nodejs"))
	}
	canonHome := canonicalizeLenient(home)
	roots := p.WritableRoots[:0]
	for _, r := range p.WritableRoots {
		if !coversHome(r, canonHome) {
			roots = append(roots, r)
		}
	}
	p.WritableRoots = unique(roots)
	var top, scripts []string
	for _, root := range cliRoots {
		if r, ok := directChildRegex(root); ok {
			top = append(top, r)
		}
		if r, ok := scriptRegex(root); ok {
			scripts = append(scripts, r)
		}
	}
	if len(top) > 0 {
		p.add("allow file-write*", top)
		if len(scripts) > 0 {
			p.add("deny file-write*", scripts)
		}
	}
	if home != "" {
		p.add("deny file-write*", pathFilters(home, homeDenyWriteLiteral, homeDenyWriteSubpath, true))
		p.add("deny file-read* file-write*", pathFilters(home, nil, homeDenyAllSubpath, true))
	}
	if dataDir != "" {
		p.add("deny file-write*", []string{filter("subpath", dataDir)})
		open := make([]string, 0, len(agentDataSubdirs)+len(reallow))
		for _, d := range agentDataSubdirs {
			open = append(open, filter("subpath", filepath.Join(dataDir, d)))
		}
		for _, d := range reallow {
			open = append(open, filter("subpath", d))
		}
		open = append(open, designWorkFilters(dataDir)...)
		p.add("allow file-write*", open)
		p.add("deny file-write*", []string{filter("subpath", filepath.Join(dataDir, "design/blobs"))})
		hidden := pathFilters(dataDir, dataDirDenyReadLiteral, dataDirDenyReadSubpath, false)
		// Source literal, prefix, subpath order matters for exact profile bytes.
		hidden = nil
		for _, d := range dataDirDenyReadLiteral {
			hidden = append(hidden, filter("literal", filepath.Join(dataDir, d)))
		}
		for _, d := range dataDirDenyReadPrefix {
			hidden = append(hidden, filter("prefix", filepath.Join(dataDir, d)))
		}
		for _, d := range dataDirDenyReadSubpath {
			hidden = append(hidden, filter("subpath", filepath.Join(dataDir, d)))
		}
		accounts := filepath.Join(dataDir, "provider-accounts")
		hidden = append(hidden, filter("subpath", accounts))
		p.add("deny file-read*", hidden)
		var own, denies []string
		for _, root := range reallow {
			if hasPrefix(root, accounts) {
				own = append(own, filter("subpath", root))
				denies = append(denies, providerRootFilters(root)...)
			}
		}
		if len(own) > 0 {
			p.add("allow file-read*", own)
			p.add("allow file-read-metadata", []string{filter("literal", accounts)})
			p.add("deny file-write*", denies)
		}
	}
	var gitDirs []string
	dotGit := canonicalizeLenient(filepath.Join(cwd, ".git"))
	if exists(dotGit) {
		gitDirs = append(gitDirs, dotGit)
	}
	for _, e := range extra {
		e = canonicalizeLenient(e)
		if exists(e) && (filepath.Base(e) == ".git" || isFile(filepath.Join(e, "HEAD"))) {
			gitDirs = append(gitDirs, e)
		}
	}
	for _, g := range unique(gitDirs) {
		p.add("deny file-write*", gitDirFilters(g))
	}
	var exec []string
	for _, path := range agentDenyExec {
		exec = append(exec, filter("literal", path))
	}
	p.add("deny process-exec", exec)
	return p
}

func (p Policy) DenyProjectAgentConfig(cwd string) Policy {
	p.TrailingRules = append([]string{}, p.TrailingRules...)
	p.add("deny file-write*", pathFilters(cwd, projectDenyWriteLiteral, projectDenyWriteSubpath, true))
	return p
}
func (p Policy) HardenReadOnly(cwd, home string) Policy {
	p = p.DenyProjectAgentConfig(cwd)
	if home == "" {
		return p
	}
	projects := canonicalizeLenient(filepath.Join(home, ".claude/projects"))
	if regexPath(projects) {
		p.TrailingRules = append(p.TrailingRules, `(deny file-write* (regex #"^`+regexEscape(projects)+`/[^/]+/memory(/|$)"))`)
	}
	p.add("deny file-read* file-write*", pathFilters(home, nil, readOnlyDenyReadSubpath, true))
	return p
}
func (p Policy) AllowProviderHome(root string) Policy {
	root = canonicalizeLenient(root)
	if root == "" || root == "/" {
		return p
	}
	p.TrailingRules = append([]string{}, p.TrailingRules...)
	p.add("allow file-write*", []string{filter("subpath", root)})
	p.add("deny file-write*", providerRootFilters(root))
	if r, ok := scriptRegex(root); ok {
		p.add("deny file-write*", []string{r})
	}
	return p
}
func ForTool(outDir string) Policy {
	// Retain source lookup order: standard temporary root before raw HOME.
	temporary := os.TempDir()
	var home *string
	if value, present := os.LookupEnv("HOME"); present {
		home = &value
	}
	return forToolWithRoots(outDir, temporary, home)
}

// ForToolCaptured uses the same source permissions and canonicalization as
// ForTool, with already captured OS roots. Nil HOME differs from present empty.
func ForToolCaptured(outDir, temporary string, home *string) Policy {
	return forToolWithRoots(outDir, temporary, home)
}

func forToolWithRoots(outDir, temporary string, home *string) Policy {
	p := Policy{Network: None}
	push := func(path string) {
		if path != "" {
			p.WritableRoots = append(p.WritableRoots, canonicalizeLenient(path))
		}
	}
	for _, path := range []string{outDir, temporary, "/tmp", "/private/tmp", "/private/var/folders"} {
		push(path)
	}
	if home != nil {
		for _, rel := range []string{"Library/Application Support/Blender", "Library/Caches", ".config/blender", ".cache"} {
			push(filepath.Join(*home, rel))
		}
	}
	p.WritableRoots = unique(p.WritableRoots)
	return p
}
func (p *Policy) add(operation string, filters []string) {
	p.TrailingRules = append(p.TrailingRules, "("+operation+" "+strings.Join(filters, " ")+")")
}
func (p Policy) ToSBPL() string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n(allow process-exec)\n(allow process-fork)\n(allow signal (target self))\n(allow sysctl-read)\n")
	if p.MachServices == nil {
		b.WriteString("(allow mach-lookup)\n")
	} else if len(p.MachServices) > 0 {
		b.WriteString("(allow mach-lookup")
		for _, name := range p.MachServices {
			fmt.Fprintf(&b, " (global-name \"%s\")", escapeString(name))
		}
		b.WriteString(")\n")
	}
	b.WriteString("(allow ipc-posix-shm)\n(allow system-socket)\n(allow file-read*)\n(allow file-ioctl)\n(allow file-write* (subpath \"/dev\"))\n")
	for _, d := range p.DenyRead {
		fmt.Fprintf(&b, "(deny file-read* %s)\n", filter("subpath", d))
	}
	for _, r := range p.WritableRoots {
		fmt.Fprintf(&b, "(allow file-write* %s)\n", filter("subpath", r))
	}
	switch p.Network {
	case LoopbackOnly:
		b.WriteString("(allow network-outbound (remote ip \"localhost:*\"))\n(allow network-bind (local ip \"localhost:*\"))\n")
	case Full:
		b.WriteString("(allow network-outbound)\n(allow network-inbound)\n(allow network-bind)\n")
	}
	for _, r := range p.TrailingRules {
		b.WriteString(r)
		b.WriteByte('\n')
	}
	return b.String()
}
func (p Policy) Wrap(program string, args []string) (string, []string) {
	return "/usr/bin/sandbox-exec", append([]string{"-p", p.ToSBPL(), program}, args...)
}
func IsSupported() bool { return runtime.GOOS == "darwin" && exists("/usr/bin/sandbox-exec") }
func UnsafeSessionCWD(path, home, dataDir string) *string {
	reason := func(s string) *string { return &s }
	if path == "" {
		return nil
	}
	p := canonicalizeLenient(path)
	if p == "/" {
		return reason("the filesystem root")
	}
	if home != "" && hasPrefix(canonicalizeLenient(home), p) {
		return reason("the home folder (or one of its parents)")
	}
	if dataDir != "" {
		data := canonicalizeLenient(dataDir)
		if p == data {
			return reason("Otto's data folder")
		}
		if hasPrefix(p, data) {
			parts := pathComponents(p)[len(pathComponents(data)):]
			work := false
			for _, d := range agentDataSubdirs {
				if parts[0] == d {
					work = true
				}
			}
			if len(parts) >= 3 && parts[0] == "design" && parts[1] != "blobs" && parts[2] == "work" {
				work = true
			}
			if !work {
				return reason("inside Otto's data folder")
			}
		}
	}
	return nil
}
func canonicalizeLenient(path string) string {
	if path == "" {
		return ""
	}
	if c, e := filepath.EvalSymlinks(path); e == nil {
		if c, e = filepath.Abs(c); e == nil {
			return c
		}
	}
	cur := path
	var tail []string
	for {
		// Rust Path.parent preserves a symlink/.. prefix. filepath.Dir would
		// clean that prefix before the filesystem can resolve its real parent.
		trimmed := strings.TrimRight(cur, "/")
		if trimmed == "" {
			break
		}
		index := strings.LastIndexByte(trimmed, '/')
		parent, name := "", trimmed
		if index >= 0 {
			parent, name = trimmed[:index], trimmed[index+1:]
			if parent == "" {
				parent = "/"
			}
		}
		if name == "." || name == ".." {
			break
		}
		tail = append(tail, name)
		if parent == "" {
			break // Rust canonicalize("") fails, unlike Go's EvalSymlinks("").
		}
		if c, e := filepath.EvalSymlinks(parent); e == nil {
			if c, e = filepath.Abs(c); e == nil {
				for i := len(tail) - 1; i >= 0; i-- {
					c = strings.TrimRight(c, "/") + "/" + tail[i]
				}
				return c
			}
		}
		cur = parent
	}
	return path
}
func hasPrefix(path, root string) bool {
	// Rust Path.starts_with compares components; unresolved .. is not cleaned.
	p, r := pathComponents(path), pathComponents(root)
	if len(r) > len(p) {
		return false
	}
	for i := range r {
		if p[i] != r[i] {
			return false
		}
	}
	return true
}
func pathComponents(path string) []string {
	var out []string
	if strings.HasPrefix(path, "/") {
		out = append(out, "/")
	}
	for i, part := range strings.Split(path, "/") {
		if part == "" || part == "." && !(i == 0 && !strings.HasPrefix(path, "/")) {
			continue
		}
		out = append(out, part)
	}
	return out
}
func coversHome(root, home string) bool { return root == "/" || home != "" && hasPrefix(home, root) }
func unique(paths []string) []string {
	sort.Strings(paths)
	out := paths[:0]
	for _, p := range paths {
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	return out
}
func exists(path string) bool { _, e := os.Stat(path); return e == nil }
func isFile(path string) bool { f, e := os.Stat(path); return e == nil && f.Mode().IsRegular() }
func escapeString(s string) string {
	return strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(lossyUTF8([]byte(s)))
}
func filter(kind, path string) string { return "(" + kind + " \"" + escapeString(path) + "\")" }
func regexPath(path string) bool      { return utf8.ValidString(path) && !strings.Contains(path, "\"") }
func regexEscape(s string) string {
	var b strings.Builder
	for _, c := range s {
		if strings.ContainsRune(`\.+*?()[]{}|^$`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}
func directChildRegex(root string) (string, bool) {
	if !regexPath(root) {
		return "", false
	}
	return `(regex #"^` + regexEscape(root) + `/[^/]+$")`, true
}
func scriptRegex(root string) (string, bool) {
	if !regexPath(root) {
		return "", false
	}
	return `(regex #"^` + regexEscape(root) + `/[^/]+\.(` + strings.Join(scriptExtensions, "|") + `)$")`, true
}
func designWorkFilters(data string) []string {
	if !regexPath(data) {
		return nil
	}
	base := "^" + regexEscape(data) + "/design/[^/]+/work"
	return []string{`(regex #"` + base + `$")`, `(regex #"` + base + `/")`}
}
func pathFilters(root string, literals, subpaths []string, canonical bool) []string {
	var out []string
	for _, group := range []struct {
		kind  string
		paths []string
	}{{"literal", literals}, {"subpath", subpaths}} {
		for _, rel := range group.paths {
			p := filepath.Join(root, rel)
			if canonical {
				p = canonicalizeLenient(p)
			}
			out = append(out, filter(group.kind, p))
		}
	}
	return out
}
func providerRootFilters(root string) []string {
	return pathFilters(root, providerRootDenyWriteLiteral, providerRootDenyWriteSubpath, true)
}
func gitDirFilters(g string) []string {
	out := []string{filter("literal", g)}
	out = append(out, pathFilters(g, gitDirDenyWriteLiteral, gitDirDenyWriteSubpath, false)...)
	if regexPath(g) {
		d := regexEscape(g)
		var files, admins []string
		for _, f := range gitDirDenyWriteLiteral {
			files = append(files, regexEscape(f))
		}
		for _, f := range gitWorktreeAdminDenyWriteLiteral {
			admins = append(admins, regexEscape(f))
		}
		out = append(out, `(regex #"^`+d+`/(worktrees/[^/]+|modules/.+)/(`+strings.Join(files, "|")+`)$")`, `(regex #"^`+d+`/(worktrees/[^/]+|modules/.+)/hooks(/|$)")`, `(regex #"^`+d+`/worktrees/[^/]+/(`+strings.Join(admins, "|")+`)$")`)
	}
	return out
}

// Decision is the source manager's process_sandbox setting classifier. Read-only
// force and host support remain separate manager decisions before calling it.
func Decision(cfg map[string]any, kind, provider string) *NetworkPolicy {
	if kind != "agent" || cfg["enabled"] != true {
		return nil
	}
	listed := func(key string) ([]string, bool) {
		items, ok := cfg[key].([]any)
		if !ok {
			return nil, false
		}
		var out []string
		for _, v := range items {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	}
	includes := func(items []string) bool {
		for _, s := range items {
			if s == provider {
				return true
			}
		}
		return false
	}
	if list, ok := listed("exempt_providers"); ok && includes(list) {
		return nil
	}
	if list, ok := listed("providers"); ok {
		switch provider {
		case "claude", "codex", "agy", "shell":
			if !includes(list) {
				return nil
			}
		}
	}
	network := Full
	switch cfg["network"] {
	case "none":
		network = None
	case "loopback":
		network = LoopbackOnly
	}
	return &network
}

func lossyUTF8(b []byte) string {
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			expected := 0
			switch {
			case b[0] >= 0xc2 && b[0] <= 0xdf:
				expected = 2
			case b[0] >= 0xe0 && b[0] <= 0xef:
				expected = 3
			case b[0] >= 0xf0 && b[0] <= 0xf4:
				expected = 4
			}
			for n < expected && n < len(b) {
				v := b[n]
				if v < 0x80 || v > 0xbf {
					break
				}
				if n == 1 && ((b[0] == 0xe0 && v < 0xa0) || (b[0] == 0xed && v > 0x9f) || (b[0] == 0xf0 && v < 0x90) || (b[0] == 0xf4 && v > 0x8f)) {
					break
				}
				n++
			}
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}
