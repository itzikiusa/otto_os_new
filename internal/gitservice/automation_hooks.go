package gitservice

import "context"

// WorktreeHooksSkipped reports the same in-tree hooks policy used by Otto's
// hardened writes. It does not change the command's hooks configuration.
func (g *LocalGit) WorktreeHooksSkipped(ctx context.Context) bool {
	return g.hooksPathInside(ctx)
}
