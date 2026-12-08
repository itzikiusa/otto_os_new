package runwithotto

import (
	"context"
	"fmt"
	"otto/internal/core"
	"otto/internal/issues"
	"strconv"
	"strings"
)

func (s *Sources) issueAccounts(ctx context.Context, creator string) ([]issues.IssueAccount, error) {
	mine, err := s.issues.ListAccounts(ctx, creator)
	if err == nil && len(mine) > 0 {
		return mine, nil
	}
	all, err := s.issues.ListAllAccounts(ctx)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, core.Error{Kind: core.Invalid, Detail: "no Jira/Confluence account configured"}
	}
	return all, nil
}

// Only the concrete Jira/Confluence callers below supply fetch. This retains the
// source first_readable ordering without exposing a substitute source backend.
func firstReadable[T any](ctx context.Context, s *Sources, run Run, what string, fetch func(issues.IssueAccount, string) (T, error)) (T, error) {
	var zero T
	accounts, err := s.issueAccounts(ctx, run.CreatedBy)
	if err != nil {
		return zero, err
	}
	tried := []string{}
	for _, a := range accounts {
		token, present, err := s.s.o.Secrets.Get(a.TokenRef)
		if err != nil {
			tried = append(tried, a.Label+": "+err.Error())
			continue
		}
		if !present {
			tried = append(tried, a.Label+": token missing")
			continue
		}
		value, err := fetch(a, token)
		if err == nil {
			return value, nil
		}
		tried = append(tried, a.Label+": "+err.Error())
	}
	if len(tried) == 0 {
		return zero, core.Error{Kind: core.Invalid, Detail: "no Jira/Confluence account connected"}
	}
	return zero, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("no account could read %s %s — %s", what, run.SourceRef, strings.Join(tried, "; "))}
}
func (s *Sources) resolveJira(ctx context.Context, run Run) (ResolvedSource, error) {
	issue, err := firstReadable(ctx, s, run, "Jira issue", func(a issues.IssueAccount, token string) (issues.IssueFull, error) {
		return s.clients.TrackerForAccount(a, token).GetIssueFull(ctx, run.SourceRef)
	})
	if err != nil {
		return ResolvedSource{}, err
	}
	comments := []string{}
	for i, c := range issue.Comments {
		if i == 5 {
			break
		}
		comments = append(comments, "- "+c.BodyMD)
	}
	body := fmt.Sprintf("Status: %s\nType: %s\nLabels: %s\n\n%s\n\n## Recent comments\n%s", issue.Status, issue.IssueType, strings.Join(issue.Labels, ", "), issue.DescriptionMD, strings.Join(comments, "\n"))
	return ResolvedSource{Title: issue.Key + ": " + issue.Summary, BodyMD: cleanSource(body), Goal: fmt.Sprintf("Implement and resolve Jira issue %s: %s", issue.Key, issue.Summary), SourceURL: &issue.URL, Metadata: sourceMeta("key", issue.Key, "type", issue.IssueType)}, nil
}
func (s *Sources) resolveConfluence(ctx context.Context, run Run) (ResolvedSource, error) {
	page, err := firstReadable(ctx, s, run, "Confluence page", func(a issues.IssueAccount, token string) (issues.ConfluencePage, error) {
		client, err := s.clients.ConfluenceForAccount(a, token)
		if err != nil {
			return issues.ConfluencePage{}, err
		}
		return client.GetPage(ctx, run.SourceRef)
	})
	if err != nil {
		return ResolvedSource{}, err
	}
	return ResolvedSource{Title: page.Title, BodyMD: cleanSource(stripTags(page.BodyStorage)), Goal: "Act on the Confluence page: " + page.Title, SourceURL: &page.URL, Metadata: sourceMeta("space", page.SpaceKey, "page_id", page.ID)}, nil
}
func sourceGitNumber(ref string) (uint64, error) {
	_, number, ok := strings.Cut(ref, "#")
	if !ok {
		return 0, core.Error{Kind: core.Invalid, Detail: "bad github ref: " + ref}
	}
	if strings.HasPrefix(number, "+") {
		number = number[1:]
	}
	n, err := strconv.ParseUint(number, 10, 64)
	if err != nil {
		return 0, core.Error{Kind: core.Invalid, Detail: "bad github number: " + ref}
	}
	return n, nil
}
func (s *Sources) resolvePR(ctx context.Context, run Run, repo RepoRef) (ResolvedSource, error) {
	pr, err := s.s.gitHost.GetPR(ctx, repo, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	comments := []string{}
	for i, c := range pr.Comments {
		if i == 8 {
			break
		}
		comments = append(comments, fmt.Sprintf("- %s: %s", c.Author, c.Body))
	}
	return ResolvedSource{Title: fmt.Sprintf("PR #%d: %s", pr.Number, pr.Title), BodyMD: cleanSource(pr.DescriptionMD + "\n\n## Discussion\n" + strings.Join(comments, "\n")), Goal: fmt.Sprintf("Address pull request #%d: %s", pr.Number, pr.Title), SourceURL: &pr.URL, RepoHint: &repo.Name, Metadata: sourceMeta("pr", pr.Number)}, nil
}
func (s *Sources) resolveIssue(ctx context.Context, run Run, repo RepoRef) (ResolvedSource, error) {
	issue, err := s.s.gitHost.GetIssue(ctx, repo, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	return ResolvedSource{Title: fmt.Sprintf("Issue #%d: %s", issue.Number, issue.Title), BodyMD: cleanSource(issue.Body), Goal: fmt.Sprintf("Resolve issue #%d: %s", issue.Number, issue.Title), SourceURL: &issue.URL, RepoHint: &repo.Name, Metadata: sourceMeta("issue", issue.Number)}, nil
}
