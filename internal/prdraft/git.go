package prdraft

import (
	"context"
	"otto/internal/core"
	"otto/internal/skillinline"
	"reflect"
	"strings"
)

type Prompt struct{ Text, SourceBranch, TargetBranch string }

// ResolvedBase is the resolved target branch and diff ref returned by a Git reader.
type ResolvedBase struct {
	Branch  string
	DiffRef string
}

// RepoReader isolates PR-draft prompt assembly from otto/internal/gitservice.
type RepoReader interface {
	CurrentBranch(ctx context.Context) (string, error)
	ResolveBase(ctx context.Context, want *string) (ResolvedBase, error)
	RangeDiffTextCapped(ctx context.Context, base, head string, maximum int) (string, bool, error)
	DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error)
	HasUncommittedChanges(ctx context.Context) (bool, error)
}

func nilRepoReader(git RepoReader) bool {
	if git == nil {
		return true
	}
	v := reflect.ValueOf(git)
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}

// BuildForRepo performs the source capped read through the actual hardened Git
// reader. A named head describes commits on that head, never the current tree.
func BuildForRepo(ctx context.Context, git RepoReader, base, head *string, skills *skillinline.Resolver) (Prompt, error) {
	if nilRepoReader(git) || skills == nil {
		return Prompt{}, core.Error{Kind: core.Invalid, Detail: "PR prompt requires actual Git and skill-inline resolver"}
	}
	source := ""
	if head != nil {
		source = *head
	} else {
		var e error
		source, e = git.CurrentBranch(ctx)
		if e != nil {
			return Prompt{}, e
		}
	}
	resolved, e := git.ResolveBase(ctx, base)
	if e != nil {
		return Prompt{}, e
	}
	var diff string
	if head != nil {
		diff, _, e = git.RangeDiffTextCapped(ctx, resolved.DiffRef, *head, 2*MaxDiff)
	} else {
		diff, _, e = git.DiffTextCapped(ctx, &resolved.DiffRef, 2*MaxDiff)
	}
	if e != nil {
		return Prompt{}, e
	}
	if strings.TrimSpace(diff) == "" {
		uncommitted := false
		if head != nil {
			if current, e := git.CurrentBranch(ctx); e == nil && current == *head {
				if dirty, e := git.HasUncommittedChanges(ctx); e == nil {
					uncommitted = dirty
				}
			}
		}
		return Prompt{}, core.Error{Kind: core.Invalid, Detail: NoPRChangesMessage(source, resolved.Branch, uncommitted)}
	}
	return Prompt{Text: BuildPrompt(source, resolved.Branch, diff, skills.Resolve("pull-request")), SourceBranch: source, TargetBranch: resolved.Branch}, nil
}
