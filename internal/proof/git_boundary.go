package proof

import (
	"context"
	"reflect"
)

// GitFileChange matches gitservice.FileChange field-for-field and JSON layout
// so ProofIdentity hashes stay bit-for-bit identical without importing gitservice.
type GitFileChange struct {
	Path     string  `json:"path"`
	OrigPath *string `json:"orig_path"`
	Kind     string  `json:"kind"`
	Staged   bool    `json:"staged"`
	Unstaged bool    `json:"unstaged"`
}

// GitRepoStatus is the narrow status projection needed by ProofIdentity.
type GitRepoStatus struct {
	Changes            []GitFileChange
	OpInProgress       *string
	UntrackedTruncated bool
}

// GitDiffFile is the narrow diff-summary entry needed by AssembleDiff and RunPRCheck.
type GitDiffFile struct {
	Path    string
	Added   *uint32
	Deleted *uint32
}

// GitRepoReader decouples proof diff assembly, tree identity hashing, command
// verification, and PR consistency checks from otto/internal/gitservice.
type GitRepoReader interface {
	Path() string
	RevParse(ctx context.Context, reference string) (string, error)
	Status(ctx context.Context) (GitRepoStatus, error)
	DiffSummary(ctx context.Context, base *string) ([]GitDiffFile, error)
	DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error)
}

func nilGitRepoReader(r GitRepoReader) bool {
	if r == nil {
		return true
	}
	v := reflect.ValueOf(r)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}
