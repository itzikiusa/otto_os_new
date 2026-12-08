package gitservice

import (
	"context"

	"otto/internal/gitread"
)

type InstalledStatusRead func(context.Context, string) (RepoStatus, bool)

func RunInstalledStatus(ctx context.Context, program string, recheck func() bool, repo string) (RepoStatus, bool) {
	return gitread.RunStatus(ctx, program, recheck, repo)
}
