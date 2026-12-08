package runwithotto

import (
	"fmt"
	"otto/internal/core"
	"strings"
	"unicode/utf8"
)

type SourceReference struct {
	Kind SourceKind
	Ref  string
	URL  *string
}
type Decision string

const (
	DecisionApprove Decision = "approve"
	DecisionReject  Decision = "reject"
)

func ParseDecision(raw string) Decision {
	lower := []byte(strings.TrimSpace(raw))
	for i, b := range lower {
		if b >= 'A' && b <= 'Z' {
			lower[i] = b + 32
		}
	}
	switch string(lower) {
	case "approve", "approved", "yes":
		return DecisionApprove
	case "reject", "rejected", "no":
		return DecisionReject
	}
	return ""
}
func leadingDigits(value string) string {
	n := 0
	for n < len(value) && value[n] >= '0' && value[n] <= '9' {
		n++
	}
	return value[:n]
}
func ParseSourceRef(input string) *SourceReference {
	s := strings.TrimSpace(input)
	if s == "" {
		return nil
	}
	for _, prefix := range []struct {
		value string
		kind  SourceKind
	}{{"finding:", SourceFinding}, {"story:", SourceProductStory}, {"test:", SourceTest}, {"report:", SourceScheduledReport}, {"jira:", SourceJira}, {"confluence:", SourceConfluence}} {
		if rest, ok := strings.CutPrefix(s, prefix.value); ok {
			rest = strings.TrimSpace(rest)
			if rest == "" {
				return nil
			}
			return &SourceReference{Kind: prefix.kind, Ref: rest}
		}
	}
	if parts := strings.Split(s, "github.com/"); len(parts) > 1 {
		path := strings.Split(parts[1], "/")
		if len(path) >= 4 && path[0] != "" && path[1] != "" {
			var kind SourceKind
			switch path[2] {
			case "pull":
				kind = SourceGithubPR
			case "issues":
				kind = SourceGithubIssue
			}
			number := leadingDigits(path[3])
			if kind != "" && number != "" {
				return &SourceReference{Kind: kind, Ref: path[0] + "/" + path[1] + "#" + number, URL: &s}
			}
		}
	}
	if parts := strings.Split(s, "/pages/"); len(parts) > 1 {
		if id := leadingDigits(parts[1]); id != "" {
			return &SourceReference{Kind: SourceConfluence, Ref: id, URL: &s}
		}
	}
	project, number, ok := strings.Cut(s, "-")
	if !ok || project == "" || number == "" || project[0] < 'A' || project[0] > 'Z' {
		return nil
	}
	for _, b := range []byte(project) {
		if !(b >= 'A' && b <= 'Z' || b >= '0' && b <= '9') {
			return nil
		}
	}
	if leadingDigits(number) != number {
		return nil
	}
	return &SourceReference{Kind: SourceJira, Ref: s}
}

type LaunchOrigin struct{ KindChat, Thread, User, CallbackURL *string }

func DetermineSource(req LaunchRequest, origin Origin, meta LaunchOrigin) (SourceReference, error) {
	if req.SourceKind != nil && req.SourceRef != nil && strings.TrimSpace(*req.SourceRef) != "" {
		return SourceReference{Kind: *req.SourceKind, Ref: strings.TrimSpace(*req.SourceRef), URL: req.URL}, nil
	}
	probe := ""
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		probe = *req.URL
	} else if req.SourceRef != nil {
		probe = *req.SourceRef
	}
	if detected := ParseSourceRef(probe); detected != nil {
		return *detected, nil
	}
	if req.SeedText != nil && strings.TrimSpace(*req.SeedText) != "" {
		handle := string(origin)
		if meta.Thread != nil {
			handle = *meta.Thread
		} else if meta.KindChat != nil {
			handle = *meta.KindChat
		}
		return SourceReference{Kind: SourceChannel, Ref: "thread:" + handle}, nil
	}
	return SourceReference{}, core.Error{Kind: core.Invalid, Detail: "could not determine the source — pass source_kind + source_ref, a recognizable URL/key (Jira key, GitHub/Confluence URL, finding:/story:/test:/report:<id>), or seed_text"}
}

type ResolvedSource struct {
	Title     string  `json:"title"`
	BodyMD    string  `json:"body_md"`
	Goal      string  `json:"goal"`
	SourceURL *string `json:"source_url"`
	RepoHint  *string `json:"repo_hint"`
	Metadata  any     `json:"metadata"`
}
type ContextPacket struct{ Prompt, Summary string }

func clipUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}
func BuildPacket(run Run, resolved ResolvedSource, repo RepoRef) ContextPacket {
	url := ""
	if resolved.SourceURL != nil {
		url = "\n" + *resolved.SourceURL
	}
	prompt := fmt.Sprintf("You are Otto, an autonomous coding agent working a single, focused change derived from a %s source item. You are already checked out on an isolated git branch inside `%s` — your current directory is the worktree, so all your edits stay isolated.\n\n# Goal\n%s\n\n# Source: %s%s\n\n%s\n\n# Working agreement\n- Make the smallest correct change that satisfies the goal.\n- Add or update tests where it makes sense, and run them if a test command is evident.\n- COMMIT your work to the current branch when done (`git add -A && git commit -m ...`). Do NOT push, open a PR, or touch any other branch — Otto handles review, proof, approval and the PR draft after you finish.\n- End by printing a short summary: what you changed, why, and how you verified it.\n", run.SourceKind, repo.Name, resolved.Goal, resolved.Title, url, resolved.BodyMD)
	return ContextPacket{Prompt: prompt, Summary: clipUTF8(fmt.Sprintf("%s\n\nSource: %s (%s)", resolved.Goal, resolved.Title, run.SourceKind), 2000)}
}
