package daemon

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"otto/internal/core"
	"otto/internal/filesystemhttp"
	"otto/internal/idedap"
	"otto/internal/ownedcommand"
	"otto/internal/sourceexec"
)

const localDelveGoBuildBudget = 2 * time.Minute

type localDelveGoSDK struct {
	root, executable, cache string
	pins                    map[string]os.FileInfo
}

func selectLocalDelveGoSDK(tempDir string, environment []string) *localDelveGoSDK {
	var root, path, cache string
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "GOROOT":
			root = value
		case "PATH":
			path = value
		case "GOCACHE":
			cache = value
		}
	}
	var executable string
	if filepath.IsAbs(root) {
		executable = filepath.Join(root, "bin", "go")
	} else {
		var dirs []string
		for _, dir := range filepath.SplitList(path) {
			if filepath.IsAbs(dir) {
				dirs = append(dirs, dir)
			}
		}
		if len(dirs) == 0 {
			return nil
		}
		var err error
		executable, err = sourceexec.ResolveProgram("go", "", []string{"PATH=" + strings.Join(dirs, string(os.PathListSeparator))})
		if err != nil {
			return nil
		}
	}
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil || !filepath.IsAbs(executable) || filepath.Base(executable) != "go" {
		return nil
	}
	root = filepath.Dir(filepath.Dir(executable))
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil
	}
	pins := map[string]os.FileInfo{executable: info}
	for _, leaf := range []string{"compile", "link"} {
		tool := filepath.Join(root, "pkg", "tool", runtime.GOOS+"_"+runtime.GOARCH, leaf)
		part, err := os.Stat(tool)
		if err != nil || !part.Mode().IsRegular() || part.Mode().Perm()&0111 == 0 {
			return nil
		}
		pins[tool] = part
	}
	if !filepath.IsAbs(cache) {
		cache = filepath.Join(tempDir, "ide-go-cache")
	}
	return &localDelveGoSDK{root: root, executable: executable, cache: cache, pins: pins}
}

type localDelveGoBuild struct {
	sdk   *localDelveGoSDK
	grant filesystemhttp.IDELocalDebugGrant
}

func (c *localDebugController) planLocalDelveGoBuild(grant filesystemhttp.IDELocalDebugGrant, sdkPath string) (*localDelveGoBuild, error) {
	if !grant.GoSource {
		return nil, nil
	}
	sdk := c.goSDK
	if sdk == nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "a host-selected Go SDK is required to Debug source"}
	}
	if sdkPath != "" {
		selected, err := filepath.EvalSymlinks(sdkPath)
		if !filepath.IsAbs(sdkPath) || err != nil || selected != sdk.root && selected != sdk.executable {
			return nil, core.Error{Kind: core.Invalid, Detail: "source Debug requires the daemon-selected Go SDK"}
		}
	}
	if rel, err := filepath.Rel(sdk.root, grant.Program); err == nil && filepath.IsLocal(rel) {
		return nil, core.Error{Kind: core.Invalid, Detail: "Go source Debug cannot build from inside its SDK"}
	}
	for _, name := range grant.GoImports {
		path := filepath.Join(sdk.root, "src", name)
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil || canonical != path {
			return nil, core.Error{Kind: core.Invalid, Detail: "Go source Debug supports standard-library imports from the selected SDK only"}
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return nil, core.Error{Kind: core.Invalid, Detail: "Go source Debug supports standard-library imports from the selected SDK only"}
		}
	}
	return &localDelveGoBuild{sdk: sdk, grant: grant}, nil
}

func (b *localDelveGoBuild) environment(private string) []string {
	return []string{
		"PATH=" + filepath.Dir(b.sdk.executable), "GOROOT=" + b.sdk.root,
		"GOCACHE=" + b.sdk.cache, "GOPATH=" + filepath.Join(private, "gopath"),
		"TMPDIR=" + private, "GOENV=off", "GOTOOLCHAIN=local", "GO111MODULE=off",
		"GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "CGO_ENABLED=0",
	}
}

func (b *localDelveGoBuild) command(private string) ownedcommand.Command {
	return ownedcommand.Command{
		Program: b.sdk.executable,
		Args: []string{"build", "-buildvcs=false", "-gcflags=all=-N -l",
			"-o", filepath.Join(private, idedap.DelveGoBuildFilename), b.grant.Program},
		Dir: b.grant.CWD, Timeout: localDelveGoBuildBudget, IgnoreStdout: true,
		Consume: func(_, stderr *os.File) ([]byte, []byte, error) {
			info, err := stderr.Stat()
			if err != nil {
				return nil, nil, err
			}
			if _, err = stderr.Seek(max(0, info.Size()-4096), io.SeekStart); err != nil {
				return nil, nil, err
			}
			data, err := io.ReadAll(io.LimitReader(stderr, 4096))
			return nil, data, err
		},
	}
}

func (sdk *localDelveGoSDK) recheck() error {
	for path, prior := range sdk.pins {
		info, err := os.Lstat(path)
		if err != nil || !os.SameFile(prior, info) || info.Size() != prior.Size() ||
			!info.ModTime().Equal(prior.ModTime()) || info.Mode().Perm()&0111 == 0 {
			return errors.New("selected Go SDK changed before Debug build")
		}
	}
	return nil
}

func (b *localDelveGoBuild) compile(ctx context.Context, owner *ownedcommand.Executor, private string) error {
	if err := b.grant.Recheck(ctx); err != nil {
		return err
	}
	if err := b.sdk.recheck(); err != nil {
		return err
	}
	result, err := owner.Run(ctx, b.command(private))
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		if detail := strings.TrimSpace(string(result.Stderr)); detail != "" {
			return errors.New("Go Debug build failed: " + detail)
		}
		return errors.New("Go Debug build failed")
	}
	if err := b.grant.Recheck(ctx); err != nil {
		return err
	}
	artifact, err := os.Lstat(filepath.Join(private, idedap.DelveGoBuildFilename))
	if err != nil || !artifact.Mode().IsRegular() || artifact.Mode().Perm()&0111 == 0 {
		return errors.New("Go Debug build did not produce an executable")
	}
	return nil
}
