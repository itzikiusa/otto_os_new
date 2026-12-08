package gitservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strings"
)

type PrSummary struct {
	Number           uint64           `json:"number"`
	Title            string           `json:"title"`
	Author           string           `json:"author"`
	State            string           `json:"state"`
	SourceBranch     string           `json:"source_branch"`
	TargetBranch     string           `json:"target_branch"`
	UpdatedAt        chronotime.Time  `json:"updated_at"`
	CreatedAt        *chronotime.Time `json:"created_at,omitempty"`
	URL              string           `json:"url"`
	Draft            *bool            `json:"draft"`
	CIStatus         *string          `json:"ci_status"`
	Labels           []string         `json:"labels"`
	ReviewerWarnings []string         `json:"reviewer_warnings,omitempty"`
	HeadSHA          *string          `json:"head_sha,omitempty"`
	IsMine           bool             `json:"is_mine,omitempty"`
	AsksMe           bool             `json:"asks_me,omitempty"`
	Review           *PrReviewSummary `json:"review,omitempty"`
}

type PrReviewSummary struct {
	Status    string `json:"status"`
	Approvals uint32 `json:"approvals"`
}

func providerSlice[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}
func (s PrSummary) MarshalJSON() ([]byte, error) {
	type plain PrSummary
	s.Labels = providerSlice(s.Labels)
	return json.Marshal(plain(s))
}

type PrPage struct {
	Items   []PrSummary `json:"items"`
	HasMore bool        `json:"has_more"`
}
type PrListResponse struct {
	Items   []PrSummary `json:"items"`
	HasMore bool        `json:"has_more"`
	Page    uint32      `json:"page"`
	PerPage uint32      `json:"per_page"`
}
type PrComment struct {
	ID        string          `json:"id"`
	Author    string          `json:"author"`
	Body      string          `json:"body"`
	Path      *string         `json:"path"`
	Line      *uint32         `json:"line"`
	CreatedAt chronotime.Time `json:"created_at"`
	Replies   []PrComment     `json:"replies"`
	Resolved  bool            `json:"resolved"`
	ThreadID  *string         `json:"thread_id"`
	Side      *string         `json:"side,omitempty"`
	Outdated  bool            `json:"outdated"`
	CanEdit   bool            `json:"can_edit,omitempty"`
	Reactions []PrReaction    `json:"reactions,omitempty"`
	CanReact  *bool           `json:"can_react,omitempty"`
}

func (c PrComment) MarshalJSON() ([]byte, error) {
	type plain PrComment
	c.Replies = providerSlice(c.Replies)
	return json.Marshal(plain(c))
}

type PrMergeCheck struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Passed bool    `json:"passed"`
	Detail *string `json:"detail,omitempty"`
}

type PrDetail struct {
	PrSummary
	DescriptionMD      string         `json:"description_md"`
	Comments           []PrComment    `json:"comments"`
	ApprovedBy         []string       `json:"approved_by"`
	Reviewers          []PrReviewer   `json:"reviewers"`
	Mergeable          *bool          `json:"mergeable"`
	MergeChecks        []PrMergeCheck `json:"merge_checks,omitempty"`
	ReactionsSupported *bool          `json:"reactions_supported,omitempty"`
}

func (d PrDetail) MarshalJSON() ([]byte, error) {
	type plain PrSummary
	s := d.PrSummary
	s.Labels = providerSlice(s.Labels)
	return json.Marshal(struct {
		plain
		DescriptionMD      string         `json:"description_md"`
		Comments           []PrComment    `json:"comments"`
		ApprovedBy         []string       `json:"approved_by"`
		Reviewers          []PrReviewer   `json:"reviewers"`
		Mergeable          *bool          `json:"mergeable"`
		MergeChecks        []PrMergeCheck `json:"merge_checks,omitempty"`
		ReactionsSupported *bool          `json:"reactions_supported,omitempty"`
	}{plain(s), d.DescriptionMD, providerSlice(d.Comments), providerSlice(d.ApprovedBy), providerSlice(d.Reviewers), d.Mergeable, d.MergeChecks, d.ReactionsSupported})
}

type IssueLite struct {
	Number uint64 `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	State  string `json:"state"`
}
type PrReviewer struct {
	Name             string           `json:"name"`
	Approved         bool             `json:"approved"`
	ChangesRequested bool             `json:"changes_requested"`
	AvatarURL        *string          `json:"avatar_url"`
	ReviewedAt       *chronotime.Time `json:"reviewed_at"`
	IsMe             bool             `json:"is_me,omitempty"`
}
type PrCommit struct {
	SHA      string          `json:"sha"`
	ShortSHA string          `json:"short_sha"`
	Author   string          `json:"author"`
	Date     chronotime.Time `json:"date"`
	Subject  string          `json:"subject"`
}
type Collaborator struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}
type RemoteRepoSummary struct {
	FullName    string `json:"full_name"`
	Name        string `json:"name"`
	CloneURL    string `json:"clone_url"`
	SSHURL      string `json:"ssh_url"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	UpdatedAt   string `json:"updated_at"`
}
type PrCheck struct {
	Name        string  `json:"name"`
	State       string  `json:"state"`
	URL         *string `json:"url"`
	StartedAt   *string `json:"started_at"`
	CompletedAt *string `json:"completed_at"`
}
type CIStatus struct {
	State  string  `json:"state"`
	Total  uint32  `json:"total"`
	Passed uint32  `json:"passed"`
	Failed uint32  `json:"failed"`
	URL    *string `json:"url"`
}

func NoCIStatus() CIStatus { return CIStatus{State: "none"} }

type TokenCheck struct {
	Login  string
	Scopes []string
}
type GitAccountTestResponse struct {
	OK     bool     `json:"ok"`
	Login  *string  `json:"login"`
	Scopes []string `json:"scopes"`
	Error  *string  `json:"error"`
}
type CreatePrRequest struct {
	Title         string    `json:"title"`
	Description   string    `json:"description"`
	SourceBranch  string    `json:"source_branch"`
	TargetBranch  string    `json:"target_branch"`
	ProofPackID   *string   `json:"proof_pack_id"`
	AllowUnproven *bool     `json:"allow_unproven"`
	Draft         *bool     `json:"draft"`
	Reviewers     *[]string `json:"reviewers"`
}
type UpdatePrRequest struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
}
type NewPrCommentRequest struct {
	Body      string  `json:"body"`
	Path      *string `json:"path"`
	Line      *uint32 `json:"line"`
	InReplyTo *string `json:"in_reply_to"`
	Side      *string `json:"side"`
	OldLine   *uint32 `json:"old_line"`
	CommitID  *string `json:"commit_id"`
}
type MergePrRequest struct {
	Strategy           string  `json:"strategy"`
	DeleteSourceBranch bool    `json:"delete_source_branch"`
	ExpectedHeadSHA    *string `json:"expected_head_sha,omitempty"`
}
type EditPrCommentRequest struct {
	Body string `json:"body"`
}
type EditPrReviewersRequest struct {
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
}

// RepoReadInvalidator clears cached repository reads for explicit manual refresh (`fresh=true`).
type RepoReadInvalidator interface {
	InvalidateRepoReads(RemoteRef)
}

// PRReviewerEditor adds and removes requested reviewers on an existing pull request.
type PRReviewerEditor interface {
	SetReviewers(context.Context, RemoteRef, uint64, []string, []string) error
}

type PrReaction struct {
	Key   string `json:"key"`
	Count uint32 `json:"count"`
	Me    bool   `json:"me"`
}

func ValidateReactionKey(key string) error {
	switch key {
	case "thumbs_up", "thumbs_down", "laugh", "hooray", "confused", "heart", "rocket", "eyes":
		return nil
	default:
		return invalid("unknown reaction " + key + " (one of: thumbs_up, thumbs_down, laugh, hooray, confused, heart, rocket, eyes)")
	}
}

type PRCommentReactor interface {
	SetCommentReaction(context.Context, RemoteRef, uint64, string, string, bool) ([]PrReaction, error)
}

// PRCommentEditor edits and deletes existing pull request comments.
type PRCommentEditor interface {
	EditComment(context.Context, RemoteRef, uint64, string, string) (PrComment, error)
	DeleteComment(context.Context, RemoteRef, uint64, string) error
}

// PRReviewInboxLister lists open pull requests requesting review from the authenticated account (`review=me`).
type PRReviewInboxLister interface {
	ListReviewRequested(context.Context, RemoteRef, uint32, uint32) (PrPage, error)
}

// PRReviewWithdrawer withdraws the bound account's approval or change request.
type PRReviewWithdrawer interface {
	Unapprove(context.Context, RemoteRef, uint64) error
	WithdrawRequestChanges(context.Context, RemoteRef, uint64) error
}

type GitProvider interface {
	ListPRs(context.Context, RemoteRef, string, uint32, uint32) (PrPage, error)
	GetPR(context.Context, RemoteRef, uint64) (PrDetail, error)
	GetIssue(context.Context, RemoteRef, uint64) (IssueLite, error)
	GetPRDiff(context.Context, RemoteRef, uint64) (DiffResponse, error)
	GetPRDiffSummary(context.Context, RemoteRef, uint64) (*DiffResponse, error)
	GetPRFileDiff(context.Context, RemoteRef, uint64, string, *string) (*DiffResponse, error)
	CreatePR(context.Context, RemoteRef, CreatePrRequest) (PrSummary, error)
	UpdatePR(context.Context, RemoteRef, uint64, UpdatePrRequest) error
	Comment(context.Context, RemoteRef, uint64, NewPrCommentRequest) (PrComment, error)
	ResolvePRThread(context.Context, RemoteRef, uint64, string, bool) error
	Approve(context.Context, RemoteRef, uint64) error
	MergePinned(context.Context, RemoteRef, uint64, string, bool, *string) error
	Decline(context.Context, RemoteRef, uint64) error
	RequestChanges(context.Context, RemoteRef, uint64, *string) error
	ListPRCommits(context.Context, RemoteRef, uint64) ([]PrCommit, error)
	ListRepos(context.Context, string, *string) ([]RemoteRepoSummary, error)
	ListCollaborators(context.Context, RemoteRef, string) ([]Collaborator, error)
	VerifyToken(context.Context) (TokenCheck, error)
	TokenExpiry(context.Context) (*chronotime.Time, error)
	CIStatus(context.Context, RemoteRef, uint64) CIStatus
	ListChecks(context.Context, RemoteRef, uint64) ([]PrCheck, error)
}

func CheckPRHead(actual *string, expected string) error {
	want := strings.ToLower(strings.TrimSpace(expected))
	have := ""
	if actual != nil {
		have = strings.ToLower(strings.TrimSpace(*actual))
	}
	if len(want) >= 7 && len(have) >= 7 && (strings.HasPrefix(have, want) || strings.HasPrefix(want, have)) {
		return nil
	}
	display := limitProviderText(have, 12)
	if display == "" {
		display = "unknown"
	}
	return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("PR changed — re-check: its head is now %s (you reviewed %s)", display, limitProviderText(want, 12))}
}
func pinnedMergeError(err error) error {
	var domain core.Error
	if errors.As(err, &domain) && domain.Kind == core.Conflict && (strings.Contains(domain.Detail, "Head branch was modified") || strings.Contains(domain.Detail, "SHA does not match")) {
		domain.Detail = "PR changed — re-check (" + domain.Detail + ")"
		return domain
	}
	return err
}
func CheckProviderRemoteReachable(kind, remote string, gitlabBase *string) error {
	host := RemoteHost(remote)
	if kind == "gitlab" {
		if gitlabBase != nil && strings.TrimSpace(*gitlabBase) != "" {
			return nil
		}
		if host != nil && *host != "gitlab.com" && *host != "www.gitlab.com" && *host != "altssh.gitlab.com" {
			return invalid(*host + " looks like a self-hosted GitLab: set this git account's API base URL (Settings → Git Accounts) — without it Otto would call gitlab.com")
		}
		return nil
	}
	if kind == "github" && host != nil && *host != "github.com" && *host != "www.github.com" && *host != "api.github.com" && *host != "ssh.github.com" {
		return invalid(*host + " looks like GitHub Enterprise, which Otto's PR integration does not support (it only talks to api.github.com)")
	}
	return nil
}
func mapPRState(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "open", "opened":
		return "open"
	case "merged":
		return "merged"
	default:
		return "declined"
	}
}
func providerTimestamp(raw string) chronotime.Time {
	timestamp, err := chronotime.ParseRFC3339(raw)
	if err != nil {
		return chronotime.Time{}
	}
	return timestamp
}
func providerTimestampOpt(raw string) *chronotime.Time {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	timestamp, err := chronotime.ParseRFC3339(raw)
	if err != nil {
		return nil
	}
	return &timestamp
}
