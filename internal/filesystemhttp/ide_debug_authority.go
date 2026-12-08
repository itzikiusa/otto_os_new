package filesystemhttp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"otto/internal/identity"
)

// IDELocalDebugAuthority borrows the same project and rooted file authority as
// the IDE's ordinary file routes. It grants no process launch authority.
type IDELocalDebugAuthority interface {
	AuthorizeLocalDebug(ctx context.Context, user identity.User, root, program, cwd string, breakpoints []string) (IDELocalDebugGrant, error)
}

type IDELocalDebugGrant struct {
	Root, Program, CWD string
	BreakpointPaths    []string
	GoSource           bool
	GoImports          []string
	checks             []ideDebugPath
}

type ideDebugPath struct {
	name         string
	info         os.FileInfo
	trackContent bool
}

func (g IDELocalDebugGrant) Recheck(ctx context.Context) error {
	for _, check := range g.checks {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := os.Lstat(check.name)
		if err != nil || !os.SameFile(check.info, current) ||
			(check.trackContent && (check.info.Size() != current.Size() || !check.info.ModTime().Equal(current.ModTime()))) {
			return forbidden("IDE debug path changed before launch")
		}
	}
	return nil
}

func (h *handler) AuthorizeLocalDebug(ctx context.Context, user identity.User, root, program, cwd string, breakpoints []string) (IDELocalDebugGrant, error) {
	if h.o.IDEProject == nil || !user.IsRoot {
		return IDELocalDebugGrant{}, forbidden("requires root")
	}
	project, err := h.openIDEProject(ctx, user, root, true)
	if err != nil {
		return IDELocalDebugGrant{}, err
	}
	defer project.dir.Close()
	rootInfo, err := project.dir.Stat(".")
	if err != nil {
		return IDELocalDebugGrant{}, filesystemError("stat debug root", project.path, err)
	}
	grant := IDELocalDebugGrant{
		Root: project.path, CWD: project.path,
		checks: []ideDebugPath{{name: project.path, info: rootInfo}},
	}
	if cwd != "" {
		raw, err := h.ideLocalPath(cwd)
		if err != nil {
			return IDELocalDebugGrant{}, err
		}
		if !filepath.IsAbs(raw) {
			raw = filepath.Join(project.path, raw)
		}
		path, err := canonicalIDE(raw)
		if err != nil {
			return IDELocalDebugGrant{}, filesystemError("resolve debug cwd", raw, err)
		}
		if !within(path, project.path) || project.protected.IsDeniedDir(path) {
			return IDELocalDebugGrant{}, forbidden("debug cwd escapes workspace or holds protected credentials")
		}
		rel, err := filepath.Rel(project.path, path)
		if err != nil {
			return IDELocalDebugGrant{}, err
		}
		info, err := project.dir.Stat(rel)
		if err != nil {
			return IDELocalDebugGrant{}, filesystemError("stat debug cwd", path, err)
		}
		if !info.IsDir() {
			return IDELocalDebugGrant{}, invalid("debug cwd must be a directory")
		}
		grant.CWD = path
		grant.checks = append(grant.checks, ideDebugPath{name: path, info: info})
	}
	grantedFile := func(raw string, executable bool) (string, error) {
		file, err := h.resolveIDEFile(ctx, user, project.path, raw, true)
		if err != nil {
			return "", err
		}
		defer file.dir.Close()
		if project.protected.InProtectedDir(file.path) || project.protected.IsDeniedFile(file.path) {
			return "", forbidden("debug source or program holds protected credentials")
		}
		fd, info, err := file.open()
		if err != nil {
			return "", err
		}
		defer fd.Close()
		source := executable && strings.HasSuffix(file.path, ".go")
		switch {
		case source:
			imports, err := validateLocalGoDebugSource(ctx, file, fd)
			if err != nil {
				return "", err
			}
			grant.GoImports = imports
			grant.GoSource = true
		case executable && info.Mode().Perm()&0111 == 0:
			return "", invalid("debug program must be a prebuilt executable or supported Go source file")
		}
		grant.checks = append(grant.checks, ideDebugPath{name: file.path, info: info, trackContent: source})
		return file.path, nil
	}
	grant.Program, err = grantedFile(program, true)
	if err != nil {
		return IDELocalDebugGrant{}, err
	}
	for _, path := range breakpoints {
		absolute, err := grantedFile(path, false)
		if err != nil {
			return IDELocalDebugGrant{}, err
		}
		grant.BreakpointPaths = append(grant.BreakpointPaths, absolute)
	}
	if err := grant.Recheck(ctx); err != nil {
		return IDELocalDebugGrant{}, err
	}
	return grant, nil
}
