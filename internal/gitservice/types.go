// Package gitservice ports otto-git's process, local repository and forge services.
package gitservice

import (
	"context"
	"strings"
	"time"
	"unicode"

	"otto/internal/core"
	"otto/internal/gitread"
)

type Options struct {
	GitBinary            string
	Environment          []string
	PersonInitiated      bool
	Lifecycle            context.Context
	LocalTimeout         time.Duration
	RemoteTimeout        time.Duration
	CloneIdleTimeout     time.Duration
	WorktreeProbeTimeout time.Duration
	WorktreePhaseTimeout time.Duration
	StdoutLimit          int
	PlanNormalizer       GitPlanNormalizer
	InstalledHistoryRead InstalledHistoryRead
	InstalledStatusRead  InstalledStatusRead
	InstalledDiffRead    InstalledDiffRead
	InstalledBlameRead   InstalledBlameRead
	InstalledUnstage     InstalledUnstage
	InstalledStage       InstalledStage
	InstalledLocalRefs   InstalledLocalRefs
	InstalledCheckout    InstalledCheckout
	InstalledStash       InstalledStash
	InstalledHunk        InstalledHunk
	InstalledCommit      InstalledCommit
}

type FileChange = gitread.FileChange
type RepoStatus = gitread.RepoStatus
type BranchInfo struct {
	Name      string  `json:"name"`
	IsCurrent bool    `json:"is_current"`
	Upstream  *string `json:"upstream"`
}
type CommitInfo struct {
	SHA      string    `json:"sha"`
	ShortSHA string    `json:"short_sha"`
	Author   string    `json:"author"`
	Date     time.Time `json:"date"`
	Subject  string    `json:"subject"`
	Parents  []string  `json:"parents"`
	Refs     []string  `json:"refs"`
}
type LogOptions struct {
	Limit  uint32
	Skip   uint32
	All    bool
	Path   *string
	Follow bool
	Grep   *string
	Author *string
	Until  *string
}
type DiffTarget struct {
	Kind string
	A    string
	B    string
}

func ParseDiffTarget(value string) (DiffTarget, error) {
	switch value {
	case "worktree", "working", "staged":
		return DiffTarget{Kind: value}, nil
	}
	if sha, ok := strings.CutPrefix(value, "commit:"); ok {
		if sha == "" {
			return DiffTarget{}, invalid("empty commit sha")
		}
		if err := guardRef(sha); err != nil {
			return DiffTarget{}, err
		}
		return DiffTarget{Kind: "commit", A: sha}, nil
	}
	if revs, ok := strings.CutPrefix(value, "range:"); ok {
		delimiter := ".."
		kind := "range"
		if strings.Contains(revs, "...") {
			delimiter = "..."
			kind = "merge_base"
		}
		a, b, ok := strings.Cut(revs, delimiter)
		if ok && a != "" && b != "" && strings.IndexFunc(a+b, unicode.IsSpace) < 0 {
			if err := guardRef(a); err != nil {
				return DiffTarget{}, err
			}
			if err := guardRef(b); err != nil {
				return DiffTarget{}, err
			}
			return DiffTarget{Kind: kind, A: a, B: b}, nil
		}
		return DiffTarget{}, invalid("bad range: " + revs)
	}
	return DiffTarget{}, invalid("bad diff target: " + value)
}
func invalid(detail string) error { return core.Error{Kind: core.Invalid, Detail: detail} }
func guardRef(value string) error {
	if strings.HasPrefix(strings.TrimLeftFunc(value, unicode.IsSpace), "-") {
		return invalid("refusing option-like git argument '" + value + "'")
	}
	if strings.ContainsAny(value, "\x00\n\r") {
		return invalid("git argument contains a control character")
	}
	return nil
}
func guardPath(value string) error {
	if value == "" {
		return invalid("path must not be empty")
	}
	if strings.ContainsAny(value, "\x00\n\r") {
		return invalid("path contains a control character")
	}
	return nil
}
func ptr(value string) *string { return &value }
