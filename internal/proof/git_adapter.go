//go:build !otto_git_plugin_only

package proof

import (
	"context"
	"otto/internal/gitservice"
)

type localGitProofReader struct {
	git *gitservice.LocalGit
}

// WrapLocalGit adapts a concrete *gitservice.LocalGit to proof.GitRepoReader.
func WrapLocalGit(git *gitservice.LocalGit) GitRepoReader {
	if git == nil {
		return nil
	}
	return localGitProofReader{git: git}
}

func (r localGitProofReader) Path() string { return r.git.Path() }

func (r localGitProofReader) RevParse(ctx context.Context, reference string) (string, error) {
	return r.git.RevParse(ctx, reference)
}

func toProofGitChanges(changes []gitservice.FileChange) []GitFileChange {
	if changes == nil {
		return nil
	}
	out := make([]GitFileChange, len(changes))
	for i := range changes {
		out[i] = GitFileChange{
			Path:     changes[i].Path,
			OrigPath: changes[i].OrigPath,
			Kind:     changes[i].Kind,
			Staged:   changes[i].Staged,
			Unstaged: changes[i].Unstaged,
		}
	}
	return out
}

func (r localGitProofReader) Status(ctx context.Context) (GitRepoStatus, error) {
	st, err := r.git.Status(ctx)
	if err != nil {
		return GitRepoStatus{}, err
	}
	return GitRepoStatus{
		Changes:            toProofGitChanges(st.Changes),
		OpInProgress:       st.OpInProgress,
		UntrackedTruncated: st.UntrackedTruncated,
	}, nil
}

func summaryTarget(base *string) gitservice.DiffTarget {
	if base != nil {
		return gitservice.DiffTarget{Kind: "range", A: *base, B: "HEAD"}
	}
	return gitservice.DiffTarget{Kind: "working"}
}

func (r localGitProofReader) DiffSummary(ctx context.Context, base *string) ([]GitDiffFile, error) {
	summary, err := r.git.Diff(ctx, summaryTarget(base), gitservice.DiffOptions{Summary: true})
	if err != nil {
		return nil, err
	}
	out := make([]GitDiffFile, len(summary.Files))
	for i := range summary.Files {
		out[i] = GitDiffFile{
			Path:    summary.Files[i].Path,
			Added:   summary.Files[i].Added,
			Deleted: summary.Files[i].Deleted,
		}
	}
	return out, nil
}

func (r localGitProofReader) DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error) {
	return r.git.DiffTextCapped(ctx, base, maximum)
}

func (s *Service) AssembleDiff(ctx context.Context, pack Pack, git *gitservice.LocalGit, base *string) (DiffAssembly, error) {
	return s.AssembleDiffFrom(ctx, pack, WrapLocalGit(git), base)
}

func (s *Service) RunCommandArtifact(ctx context.Context, pack Pack, git *gitservice.LocalGit, command string, kindHint *string) (ArtifactStatus, error) {
	return s.RunCommandArtifactFrom(ctx, pack, WrapLocalGit(git), command, kindHint)
}

func (s *Service) RunPRCheck(ctx context.Context, pack Pack, title, description string, base *string, git *gitservice.LocalGit, by string) (PRConsistencyReport, error) {
	return s.RunPRCheckFrom(ctx, pack, title, description, base, WrapLocalGit(git), by)
}

func ProofIdentity(ctx context.Context, git *gitservice.LocalGit) *string {
	return ProofIdentityFrom(ctx, WrapLocalGit(git))
}

func proofChangesJSON(changes []gitservice.FileChange) ([]byte, error) {
	return proofGitChangesJSON(toProofGitChanges(changes))
}

func hashProofTree(ctx context.Context, root, head string, changes []gitservice.FileChange) *string {
	return hashProofGitTree(ctx, root, head, toProofGitChanges(changes))
}
