package filesystemhttp

import (
	"context"

	"otto/internal/identity"
)

// IDELocalDebugBreakpointAuthority checks new source paths in an already
// admitted local session without treating its debuggee as a file capability.
type IDELocalDebugBreakpointAuthority interface {
	AuthorizeLocalDebugBreakpoints(ctx context.Context, user identity.User, root string, paths []string) (IDELocalDebugGrant, error)
}

func (h *handler) AuthorizeLocalDebugBreakpoints(ctx context.Context, user identity.User, root string, paths []string) (IDELocalDebugGrant, error) {
	if h.o.IDEProject == nil || !user.IsRoot {
		return IDELocalDebugGrant{}, forbidden("requires root")
	}
	project, err := h.openIDEProject(ctx, user, root, true)
	if err != nil {
		return IDELocalDebugGrant{}, err
	}
	defer project.dir.Close()
	info, err := project.dir.Stat(".")
	if err != nil {
		return IDELocalDebugGrant{}, filesystemError("stat debug root", project.path, err)
	}
	grant := IDELocalDebugGrant{Root: project.path, checks: []ideDebugPath{{name: project.path, info: info}}}
	for _, path := range paths {
		file, err := h.resolveIDEFile(ctx, user, project.path, path, true)
		if err != nil {
			return IDELocalDebugGrant{}, err
		}
		if project.protected.InProtectedDir(file.path) || project.protected.IsDeniedFile(file.path) {
			_ = file.dir.Close()
			return IDELocalDebugGrant{}, forbidden("debug breakpoint source holds protected credentials")
		}
		fd, info, err := file.open()
		_ = file.dir.Close()
		if err != nil {
			return IDELocalDebugGrant{}, err
		}
		_ = fd.Close()
		grant.BreakpointPaths = append(grant.BreakpointPaths, file.path)
		grant.checks = append(grant.checks, ideDebugPath{name: file.path, info: info})
	}
	return grant, grant.Recheck(ctx)
}
