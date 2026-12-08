package lsphttp

import (
	"context"
	"fmt"
	"os"
	"otto/internal/access"
	"otto/internal/identity"
	"otto/internal/resourceaccess"
	"otto/internal/sandbox"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
)

func canonical(p string) string {
	if c, e := filepath.EvalSymlinks(p); e == nil {
		if absolute, err := filepath.Abs(c); err == nil {
			return absolute
		}
	}
	return p
}
func within(p, base string) bool {
	return p == base || strings.HasPrefix(p, strings.TrimRight(base, string(os.PathSeparator))+string(os.PathSeparator))
}
func (h *Handler) ownSessionRoot(ctx context.Context, u identity.User, root string) bool {
	base := canonical(h.o.DataDir)
	areas := sandbox.AgentDataDirectories()
	inArea := false
	for _, area := range areas {
		if within(root, filepath.Join(base, area)) {
			inArea = true
			break
		}
	}
	if !inArea {
		return false
	}
	rawPrefix := strings.TrimRight(h.o.DataDir, "/") + "/"
	canonPrefix := strings.TrimRight(base, "/") + "/"
	rows, e := h.o.Store.Reader.QueryContext(ctx, `SELECT id,cwd FROM sessions WHERE archived=0 AND cwd<>'' AND (created_by=?1 OR workspace_id IN (SELECT workspace_id FROM workspace_members WHERE user_id=?1 AND role='admin')) AND (substr(cwd,1,length(?2))=?2 OR substr(cwd,1,length(?3))=?3)`, u.ID, rawPrefix, canonPrefix)
	if e != nil {
		return false
	}
	// Match source fetch_all: release the narrowed SQL cursor before reloading
	// actual session/resource permissions. Never hold a read lease across them.
	type candidate struct{ id, cwd string }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if rows.Scan(&c.id, &c.cwd) != nil {
			rows.Close()
			return false
		}
		candidates = append(candidates, c)
	}
	err := rows.Err()
	rows.Close()
	if err != nil {
		return false
	}
	sessions := sessionsrepo.New(h.o.Store)
	resources := resourceaccess.New(h.o.Store)
	for _, c := range candidates {
		real, e := filepath.EvalSymlinks(c.cwd)
		if e != nil {
			continue
		}
		real, e = filepath.Abs(real)
		if e != nil || !within(root, real) {
			continue
		}
		sessionWork := false
		for _, area := range areas {
			dir := filepath.Join(base, area)
			if real != dir && within(real, dir) {
				sessionWork = true
				break
			}
		}
		if !sessionWork {
			continue
		}
		row, e := sessions.Get(ctx, c.id)
		if e != nil || resources.Check(ctx, u, row) != nil {
			continue
		}
		if access.SessionOwnerOrAdmin(ctx, h.roles, u, row.WorkspaceID, row.CreatedBy) {
			return true
		}
	}

	return false
}
func (h *Handler) rootVisible(ctx context.Context, u identity.User, root string) (bool, error) {
	member, e := workspaces.New(h.o.Store).ListForUser(ctx, u.ID)
	if e != nil {
		return false, e
	}
	for _, w := range member {
		if w.ID == workspaces.ScratchWorkspaceID {
			continue
		}
		paths := []string{w.RootPath}
		rows, e := h.o.Store.Reader.QueryContext(ctx, "SELECT path FROM repos WHERE workspace_id=?", w.ID)
		if e == nil {
			for rows.Next() {
				var p string
				if rows.Scan(&p) == nil {
					paths = append(paths, p)
				}
			}
			rows.Close()
		}
		for _, p := range paths {
			if strings.TrimSpace(p) != "" && within(root, canonical(p)) {
				return true, nil
			}
		}
	}
	scratch, e := workspaces.New(h.o.Store).Get(ctx, workspaces.ScratchWorkspaceID)
	return e == nil && strings.TrimSpace(scratch.RootPath) != "" && root == canonical(scratch.RootPath), nil
}
func (h *Handler) authorizeRoot(ctx context.Context, u identity.User, root string) error {
	if h.o.ScratchRoot != nil {
		if matched, allowed := h.o.ScratchRoot(u, root); matched {
			if !allowed {
				return forbidden("Scratches belong to their owner")
			}
			if h.o.Protected.IsDeniedDir(root) || (!u.IsRoot && h.o.Protected.InProtectedDir(root)) {
				return forbidden("target root holds protected credentials or Otto state")
			}
			return nil
		}
	}
	if u.IsRoot || h.ownSessionRoot(ctx, u, root) {
		return nil
	}
	if h.o.Protected.InProtectedDir(root) || h.o.Protected.IsDeniedFile(root) {
		return forbidden(fmt.Sprintf("%s holds credentials or Otto's own state; only the root user can open it", root))
	}
	visible, e := h.rootVisible(ctx, u, root)
	if e != nil {
		return e
	}
	if !visible {
		return forbidden("root is not inside a workspace you can access")
	}
	return nil
}
