package gitservice

import "context"

// RangeDiffTextCapped describes only a named head's committed changes from its
// merge-base with base. It shares the existing hardened bounded diff machinery.
func (g *LocalGit) RangeDiffTextCapped(ctx context.Context, base, head string, maximum int) (string, bool, error) {
	if e := guardRef(base); e != nil {
		return "", false, e
	}
	if e := guardRef(head); e != nil {
		return "", false, e
	}
	if !g.verify(ctx, head) {
		return "", false, invalid("unknown source branch '" + head + "'")
	}
	return g.rawDiffCapped(ctx, rawDiffArguments("-M", "--end-of-options", base+"..."+head, "--"), maximum)
}
