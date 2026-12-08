package locallsp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// GoLease comes from the host after workspace, project, owner and environment authorization.
// The worker never resolves a client-supplied executable or inherits its own environment.
type GoLease struct {
	ProjectRoot string
	ModuleRoot  string
	Executable  string
	Env         []string
	BuildTags   []string
}

// LocalLease carries a host-authorized local project root and server executable.
type LocalLease struct {
	ProjectRoot string
	ModuleRoot  string
	Executable  string
	Env         []string
}

type LocalLaunch struct {
	ProjectRoot string
	Root        string
	Executable  string
	Args        []string
	Env         []string
}

type GoLaunch struct {
	LocalLaunch
	Settings GoSettings
}

type GoSettings struct {
	BuildFlags         []string        `json:"buildFlags"`
	DirectoryFilters   []string        `json:"directoryFilters"`
	CompleteUnimported bool            `json:"completeUnimported"`
	SymbolScope        string          `json:"symbolScope"`
	SemanticTokens     bool            `json:"semanticTokens"`
	NoSemanticString   bool            `json:"noSemanticString"`
	NoSemanticNumber   bool            `json:"noSemanticNumber"`
	Hints              map[string]bool `json:"hints"`
}

// PlanGo constructs the local gopls launch from an authorized lease.
func PlanGo(lease GoLease) (GoLaunch, error) {
	launch, err := planLocal(LocalLease{ProjectRoot: lease.ProjectRoot, ModuleRoot: lease.ModuleRoot, Executable: lease.Executable, Env: lease.Env})
	if err != nil {
		return GoLaunch{}, err
	}
	for _, entry := range []string{"GOGC=150", "GOMEMLIMIT=900MiB"} {
		key, _, _ := strings.Cut(entry, "=")
		if !hasEnv(launch.Env, key) {
			launch.Env = append(launch.Env, entry)
		}
	}
	flags := []string{"-mod=mod"}
	if tags := canonicalBuildTags(lease.BuildTags); len(tags) > 0 {
		flags = append(flags, "-tags="+strings.Join(tags, ","))
	}
	return GoLaunch{LocalLaunch: launch,
		Settings: GoSettings{
			BuildFlags: flags,
			DirectoryFilters: []string{"-**/node_modules", "-**/target", "-**/.git", "-**/dist", "-**/build", "-**/.svelte-kit",
				"-**/__pycache__", "-**/vendor", "-**/testdata", "-**/.idea", "-**/coverage"},
			CompleteUnimported: true, SymbolScope: "workspace", SemanticTokens: true, NoSemanticString: true, NoSemanticNumber: true,
			Hints: map[string]bool{"parameterNames": true, "assignVariableTypes": true, "rangeVariableTypes": true, "functionTypeParameters": true},
		}}, nil
}

func planLocal(lease LocalLease) (LocalLaunch, error) {
	project, err := canonicalDirectory(lease.ProjectRoot)
	if err != nil {
		return LocalLaunch{}, fmt.Errorf("authorized project root: %w", err)
	}
	module, err := canonicalDirectory(lease.ModuleRoot)
	if err != nil {
		return LocalLaunch{}, fmt.Errorf("authorized module root: %w", err)
	}
	if !containsPath(project, module) {
		return LocalLaunch{}, errors.New("module root leaves the authorized project")
	}
	if !filepath.IsAbs(lease.Executable) {
		return LocalLaunch{}, errors.New("a resolved absolute language server executable is required")
	}
	info, err := os.Stat(lease.Executable)
	if err != nil || !info.Mode().IsRegular() {
		return LocalLaunch{}, errors.New("the authorized language server executable is unavailable")
	}
	return LocalLaunch{ProjectRoot: project, Root: module, Executable: lease.Executable, Args: []string{}, Env: append([]string{}, lease.Env...)}, nil
}

// PlanCpp builds the frozen local clangd flags and finds a compilation database within the lease.
func PlanCpp(lease LocalLease) (LocalLaunch, error) {
	launch, err := planLocal(lease)
	if err != nil {
		return LocalLaunch{}, err
	}
	launch.Args = []string{"--background-index", "--clang-tidy", "--header-insertion=iwyu", "--completion-style=detailed", "--pch-storage=disk", "-j=4"}
	for _, rel := range []string{"", "build", "cmake-build-debug", "cmake-build-release", "out/build", "out/build/debug", "builddir", "build/debug", "build/Debug", ".vscode", "Intermediate/ProjectFiles"} {
		dir := filepath.Join(launch.Root, rel)
		canonicalDir, err := canonicalDirectory(dir)
		if err != nil || !containsPath(launch.ProjectRoot, canonicalDir) {
			continue
		}
		file, err := filepath.EvalSymlinks(filepath.Join(canonicalDir, "compile_commands.json"))
		if err != nil || !containsPath(launch.ProjectRoot, file) {
			continue
		}
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
			launch.Args = append(launch.Args, "--compile-commands-dir="+dir)
			break
		}
	}
	return launch, nil
}

func hasEnv(environment []string, key string) bool {
	for _, entry := range environment {
		if strings.HasPrefix(entry, key+"=") {
			return true
		}
	}
	return false
}

func canonicalBuildTags(entries []string) []string {
	tags := make([]string, 0, 32)
	seen := make(map[string]bool)
	for _, entry := range entries {
		for _, tag := range strings.FieldsFunc(entry, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
			if len(tags) < 32 && !seen[tag] && validTag(tag) {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
	}
	sort.Strings(tags)
	return tags
}

func validTag(tag string) bool {
	if len(tag) == 0 || len(tag) > 64 || tag[0] == '-' {
		return false
	}
	return strings.IndexFunc(tag, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.-", r))
	}) < 0
}

func canonicalDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("expected an absolute directory")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("expected a directory")
	}
	return real, nil
}

func containsPath(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
