package proof

import (
	"context"
	"fmt"
	"otto/internal/commandrun"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

type DiffAssembly struct {
	Status       string   `json:"status"`
	FilesChanged *uint    `json:"files_changed,omitempty"`
	Commands     []string `json:"commands,omitempty"`
}

func (s *Service) AssembleDiffFrom(ctx context.Context, pack Pack, git GitRepoReader, base *string) (DiffAssembly, error) {
	if nilGitRepoReader(git) {
		return DiffAssembly{}, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
	}
	head, err := git.RevParse(ctx, "HEAD")
	if err != nil {
		return DiffAssembly{Status: "not_a_git_repo", Commands: []string{"git rev-parse HEAD: " + err.Error()}}, nil
	}
	identity := ProofIdentityFrom(ctx, git)
	failed := func(command string, err error) (DiffAssembly, error) {
		return DiffAssembly{Status: "diff_failed", Commands: []string{fmt.Sprintf("%s: %s", command, err)}}, nil
	}
	files, err := git.DiffSummary(ctx, base)
	if err != nil {
		return failed("git diff --raw --numstat", err)
	}
	if len(files) == 0 {
		return DiffAssembly{Status: "no_changes"}, nil
	}
	text, _, err := git.DiffTextCapped(ctx, base, 2*StoreCap)
	if err != nil {
		return failed("git diff", err)
	}
	afterHead, err := git.RevParse(ctx, "HEAD")
	if err != nil {
		return DiffAssembly{}, err
	}
	if afterHead != head {
		return DiffAssembly{}, core.Error{Kind: core.Conflict, Detail: "repository HEAD changed while assembling proof; retry"}
	}
	afterIdentity := ProofIdentityFrom(ctx, git)
	if identity == nil || afterIdentity == nil || *identity != *afterIdentity {
		identity = nil
	}
	var additions, deletions uint32
	risky := []string{}
	for _, file := range files {
		if file.Added != nil {
			additions += *file.Added
		}
		if file.Deleted != nil {
			deletions += *file.Deleted
		}
		if IsRiskyFile(file.Path) {
			risky = append(risky, file.Path)
		}
	}
	metadata := orderedjson.New()
	metadata.Set("head_commit", head)
	metadata.Set("proof_identity", identity)
	metadata.Set("files_changed", len(files))
	metadata.Set("additions", additions)
	metadata.Set("deletions", deletions)
	metadata.Set("risky_files", risky)
	_, err = s.UpsertContentArtifact(ctx, pack, ArtifactDiff, "Working tree diff", text, ArtifactInfo, metadata, "otto")
	if err != nil {
		return DiffAssembly{}, err
	}
	count := uint(len(files))
	return DiffAssembly{Status: "assembled", FilesChanged: &count}, nil
}

func (s *Service) RunCommandArtifactFrom(ctx context.Context, pack Pack, git GitRepoReader, command string, kindHint *string) (ArtifactStatus, error) {
	if nilGitRepoReader(git) {
		return ArtifactFailed, core.Error{Kind: core.Conflict, Detail: "git runtime is not installed"}
	}
	before := ProofIdentityFrom(ctx, git)
	result := commandrun.Verify(ctx, git.Path(), command, 600)
	after := ProofIdentityFrom(ctx, git)
	if before == nil || after == nil || *before != *after {
		before = nil
	}
	kind := ClassifyTestKind(command)
	if kindHint != nil {
		kind = *kindHint
	}
	status := ArtifactFailed
	if result.Success {
		status = ArtifactPassed
	}
	metadata := orderedjson.New()
	metadata.Set("proof_identity", before)
	metadata.Set("test_kind", kind)
	metadata.Set("exit_code", result.ExitCode)
	metadata.Set("duration_ms", result.DurationMS)
	_, err := s.UpsertContentArtifact(ctx, pack, ArtifactCommand, command, result.Output, status, metadata, "otto")
	return status, err
}
