package gitservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strconv"
	"strings"
	"sync"
)

const githubBase = "https://api.github.com"

type Github struct {
	http        *ProviderHTTP
	token, base string
}

func NewGithub(token string, options ProviderHTTPOptions) *Github {
	return newGithubWithBase(token, githubBase, options)
}
func newGithubWithBase(token, base string, options ProviderHTTPOptions) *Github {
	return &Github{NewProviderHTTP("github", options), token, strings.TrimRight(base, "/")}
}
func (g Github) String() string   { return "Github{token:REDACTED}" }
func (g Github) GoString() string { return g.String() }
func (g *Github) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, g.http.transportError(err)
		}
		input = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, input)
	if err != nil {
		return nil, g.http.transportError(err)
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
func githubPRPath(r RemoteRef) string    { return "/repos/" + r.Owner + "/" + r.Repo + "/pulls" }
func githubIssuePath(r RemoteRef) string { return "/repos/" + r.Owner + "/" + r.Repo + "/issues" }
func (g *Github) value(ctx context.Context, method, path string, body any, cached bool) (any, error) {
	req, err := g.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if cached {
		raw, err = g.http.GetCachedJSON(req)
	} else {
		raw, err = g.http.JSON(req)
	}
	if err != nil {
		return nil, err
	}
	value, err := decodeProviderValue(raw)
	if err != nil {
		return nil, g.http.transportError(err)
	}
	return value, nil
}
func (g *Github) ok(ctx context.Context, method, path string, body any) error {
	req, err := g.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	return g.http.OK(req)
}
func (g *Github) rows(ctx context.Context, path string, cached bool) ([]any, error) {
	req, err := g.request(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	raw, err := g.http.PaginateJSON(req, "Authorization", "Bearer "+g.token, cached)
	if err != nil {
		return nil, err
	}
	return valueRawRows(raw)
}
func (g *Github) prRaw(ctx context.Context, r RemoteRef, number uint64) (any, error) {
	return g.value(ctx, "GET", fmt.Sprintf("%s/%d", githubPRPath(r), number), nil, true)
}
func githubSummary(value any) PrSummary {
	state := mapPRState(valueString(value, "state"))
	if valueStringOption(value, "merged_at") != nil {
		state = "merged"
	}
	draft := false
	if d := valueBool(value, "draft"); d != nil {
		draft = *d
	}
	labels := []string{}
	for _, label := range valueArray(value, "labels") {
		if name, ok := valueAt(label, "name").(string); ok {
			labels = append(labels, name)
		}
	}
	return PrSummary{Number: valueUint(value, "number"), Title: valueString(value, "title"), Author: valueString(value, "user", "login"), State: state, SourceBranch: valueString(value, "head", "ref"), TargetBranch: valueString(value, "base", "ref"), UpdatedAt: providerTimestamp(valueString(value, "updated_at")), CreatedAt: providerTimestampOpt(valueString(value, "created_at")), URL: valueString(value, "html_url"), Draft: &draft, Labels: labels, ReviewerWarnings: []string{}, HeadSHA: valueStringOption(value, "head", "sha")}
}
func (g *Github) ListPRs(ctx context.Context, r RemoteRef, state string, page, perPage uint32) (PrPage, error) {
	forgeState := ""
	switch state {
	case "open":
		forgeState = "open"
	case "merged", "declined":
		forgeState = "closed"
	case "all":
		forgeState = "all"
	default:
		return PrPage{}, invalid("bad pr state: " + state)
	}
	req, err := g.request(ctx, "GET", fmt.Sprintf("%s?state=%s&per_page=%d&page=%d", githubPRPath(r), forgeState, perPage, page), nil)
	if err != nil {
		return PrPage{}, err
	}
	body, next, err := g.http.GetCachedPage(req)
	if err != nil {
		return PrPage{}, err
	}
	value, err := decodeProviderValue(json.RawMessage(body))
	if err != nil {
		return PrPage{}, g.http.transportError(err)
	}
	me, _ := g.me(ctx)
	result := PrPage{Items: []PrSummary{}, HasMore: next != nil}
	for _, row := range valueArray(value) {
		summary := githubSummary(row)
		if (state == "merged" || state == "declined") && summary.State != state {
			continue
		}
		stampGithubSummaryMe(&summary, row, me)
		result.Items = append(result.Items, summary)
	}
	return result, nil
}

type githubIdentity struct {
	ID    uint64 `json:"id"`
	Login string `json:"login"`
}

func (g *Github) me(ctx context.Context) (*githubIdentity, error) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+g.token)
	key := "github-me:" + providerPageKey(g.base+"/user", headers)
	if body, ok := g.http.cache.lookup.get(key); ok {
		var id githubIdentity
		if json.Unmarshal([]byte(body), &id) == nil && (id.ID > 0 || id.Login != "") {
			return &id, nil
		}
	}
	value, err := g.value(ctx, "GET", "/user", nil, false)
	if err != nil {
		return nil, err
	}
	id := githubIdentity{ID: valueUint(value, "id"), Login: strings.TrimSpace(valueString(value, "login"))}
	if id.ID == 0 && id.Login == "" {
		return nil, core.Error{Kind: core.Conflict, Detail: "could not tell which GitHub account this is (GET /user returned empty identity)"}
	}
	if raw, err := json.Marshal(id); err == nil {
		g.http.cache.lookup.put(key, string(raw))
	}
	return &id, nil
}
func githubRequestedFrom(pr any, me *githubIdentity) bool {
	for _, row := range valueArray(pr, "requested_reviewers") {
		if me.ID > 0 && valueUint(row, "id") == me.ID {
			return true
		}
		if me.Login != "" && asciiLower(valueString(row, "login")) == asciiLower(me.Login) {
			return true
		}
	}
	return false
}
func (g *Github) ListReviewRequested(ctx context.Context, r RemoteRef, page, perPage uint32) (PrPage, error) {
	me, err := g.me(ctx)
	if err != nil {
		return PrPage{}, core.Error{Kind: core.Conflict, Detail: "could not tell which GitHub account this is (GET /user failed), so the reviews requested from you cannot be listed"}
	}
	req, err := g.request(ctx, "GET", fmt.Sprintf("%s?state=open&per_page=%d&page=%d", githubPRPath(r), perPage, page), nil)
	if err != nil {
		return PrPage{}, err
	}
	body, next, err := g.http.GetCachedPage(req)
	if err != nil {
		return PrPage{}, err
	}
	value, err := decodeProviderValue(json.RawMessage(body))
	if err != nil {
		return PrPage{}, g.http.transportError(err)
	}
	result := PrPage{Items: []PrSummary{}, HasMore: next != nil}
	for _, row := range valueArray(value) {
		if githubRequestedFrom(row, me) {
			result.Items = append(result.Items, githubSummary(row))
		}
	}
	return result, nil
}
func (g *Github) InvalidateRepoReads(r RemoteRef) {
	g.http.cache.Invalidate(g.base + githubPRPath(r))
}
func (g *Github) SetReviewers(ctx context.Context, r RemoteRef, n uint64, add, remove []string) error {
	path := fmt.Sprintf("%s/%d/requested_reviewers", githubPRPath(r), n)
	if len(add) > 0 {
		if _, err := g.value(ctx, "POST", path, map[string]any{"reviewers": add}, false); err != nil {
			return err
		}
	}
	if len(remove) > 0 {
		if err := g.ok(ctx, "DELETE", path, map[string]any{"reviewers": remove}); err != nil {
			return err
		}
	}
	g.InvalidateRepoReads(r)
	return nil
}
func githubComment(value any, path *string, line *uint32) PrComment {
	return PrComment{ID: strconv.FormatUint(valueUint(value, "id"), 10), Author: valueString(value, "user", "login"), Body: valueString(value, "body"), Path: path, Line: line, CreatedAt: providerTimestamp(valueString(value, "created_at")), Replies: []PrComment{}}
}
func githubReviewAnchor(value any) (*uint32, *string, bool) {
	sideOf := func(key string) *string {
		switch valueString(value, key) {
		case "LEFT":
			return ptr("old")
		case "RIGHT":
			return ptr("new")
		}
		return nil
	}
	side := sideOf("side")
	if line := valueUintOption(value, "line"); line != nil {
		n := uint32(*line)
		return &n, side, false
	}
	var line *uint32
	if original := valueUintOption(value, "original_line"); original != nil {
		n := uint32(*original)
		line = &n
	}
	if old := sideOf("original_side"); old != nil {
		side = old
	}
	return line, side, line != nil
}
func (g *Github) graphql(ctx context.Context, query string, variables any) (any, error) {
	raw, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return nil, g.http.transportError(err)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", g.base+"/graphql", bytes.NewReader(raw))
	if err != nil {
		return nil, g.http.transportError(err)
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")
	data, err := g.http.JSON(req)
	if err != nil {
		return nil, err
	}
	value, err := decodeProviderValue(data)
	if err != nil {
		return nil, g.http.transportError(err)
	}
	failures := valueArray(value, "errors")
	if len(failures) > 0 {
		return nil, core.Error{Kind: core.Upstream, Detail: "github graphql: " + valueString(failures[0], "message")}
	}
	return value, nil
}
func (g *Github) threadsMemoURL(r RemoteRef, n uint64) string {
	return fmt.Sprintf("%s/repos/%s/%s/pulls/%d/review-threads#graphql", g.base, r.Owner, r.Repo, n)
}
func (g *Github) reviewThreads(ctx context.Context, r RemoteRef, n uint64) ([]any, error) {
	memoURL := g.threadsMemoURL(r, n)
	auth := "Bearer " + g.token
	if body, ok := g.http.cache.MemoRead(memoURL, auth); ok {
		if value, err := decodeProviderValue(json.RawMessage(body)); err == nil {
			if nodes, ok := value.([]any); ok {
				return nodes, nil
			}
		}
	}
	generation := g.http.cache.WriteGeneration(memoURL)
	const query = "query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100){nodes{id isResolved comments(first:50){nodes{databaseId}}}}}}}"
	value, err := g.graphql(ctx, query, map[string]any{"owner": r.Owner, "name": r.Repo, "number": n})
	if err != nil {
		return nil, err
	}
	nodes := valueArray(value, "data", "repository", "pullRequest", "reviewThreads", "nodes")
	if body, err := json.Marshal(nodes); err == nil {
		g.http.cache.MemoStore(memoURL, auth, string(body), generation)
	}
	return nodes, nil
}
func githubThreadResolution(comments []PrComment, nodes []any) {
	type resolution struct {
		id       string
		resolved bool
	}
	byComment := map[string]resolution{}
	for _, node := range nodes {
		id := valueString(node, "id")
		if id == "" {
			continue
		}
		resolved := false
		if b := valueBool(node, "isResolved"); b != nil {
			resolved = *b
		}
		for _, comment := range valueArray(node, "comments", "nodes") {
			idNumber := valueUint(comment, "databaseId")
			if idNumber > 0 {
				byComment[strconv.FormatUint(idNumber, 10)] = resolution{id, resolved}
			}
		}
	}
	for i := range comments {
		if state, ok := byComment[comments[i].ID]; ok {
			comments[i].ThreadID = ptr(state.id)
			comments[i].Resolved = state.resolved
		}
	}
}
func (g *Github) GetPR(ctx context.Context, r RemoteRef, n uint64) (PrDetail, error) {
	pr, err := g.prRaw(ctx, r, n)
	if err != nil {
		return PrDetail{}, err
	}
	var issueComments, reviewComments, reviews, threads []any
	var issueErr, reviewErr, reviewsErr, threadsErr error
	var me *githubIdentity
	var ci CIStatus
	var jobs sync.WaitGroup
	jobs.Add(5)
	go func() {
		defer jobs.Done()
		me, _ = g.me(ctx)
	}()
	go func() {
		defer jobs.Done()
		issueComments, issueErr = g.rows(ctx, fmt.Sprintf("%s/%d/comments?per_page=100", githubIssuePath(r), n), true)
	}()
	go func() {
		defer jobs.Done()
		reviewComments, reviewErr = g.rows(ctx, fmt.Sprintf("%s/%d/comments?per_page=100", githubPRPath(r), n), true)
		if reviewErr == nil && len(reviewComments) > 0 {
			threads, threadsErr = g.reviewThreads(ctx, r, n)
		}
	}()
	go func() {
		defer jobs.Done()
		reviews, reviewsErr = g.rows(ctx, fmt.Sprintf("%s/%d/reviews?per_page=100", githubPRPath(r), n), true)
	}()
	go func() { defer jobs.Done(); ci = g.fetchCIForSHA(ctx, r, valueString(pr, "head", "sha")) }()
	jobs.Wait()
	for _, err := range []error{issueErr, reviewErr, reviewsErr} {
		if err != nil {
			return PrDetail{}, err
		}
	}
	ownsComment := func(row any) bool {
		if me == nil {
			return false
		}
		if me.ID > 0 && valueUint(row, "user", "id") == me.ID {
			return true
		}
		return me.Login != "" && asciiLower(valueString(row, "user", "login")) == asciiLower(me.Login)
	}
	canReactTrue := true
	comments := []PrComment{}
	for _, row := range issueComments {
		c := githubComment(row, nil, nil)
		c.CanEdit = ownsComment(row)
		c.CanReact = &canReactTrue
		c.Reactions = githubReactionsFromRollup(row)
		comments = append(comments, c)
	}
	top := []PrComment{}
	type reply struct {
		parent  uint64
		comment PrComment
	}
	replies := []reply{}
	for _, row := range reviewComments {
		line, side, outdated := githubReviewAnchor(row)
		comment := githubComment(row, valueStringOption(row, "path"), line)
		comment.Side, comment.Outdated = side, outdated
		comment.CanEdit = ownsComment(row)
		comment.CanReact = &canReactTrue
		comment.Reactions = githubReactionsFromRollup(row)
		if parent := valueUintOption(row, "in_reply_to_id"); parent != nil {
			replies = append(replies, reply{*parent, comment})
		} else {
			top = append(top, comment)
		}
	}
	for _, row := range replies {
		found := false
		for i := range top {
			if top[i].ID == strconv.FormatUint(row.parent, 10) {
				top[i].Replies = append(top[i].Replies, row.comment)
				found = true
				break
			}
		}
		if !found {
			top = append(top, row.comment)
		}
	}
	if threadsErr == nil && len(top) > 0 {
		githubThreadResolution(top, threads)
	}
	if me != nil {
		g.stampGithubMyReactions(ctx, r, comments, top, me)
	}
	comments = append(comments, top...)
	reviewers := []PrReviewer{}
	for _, row := range reviews {
		name := valueString(row, "user", "login")
		if name == "" {
			continue
		}
		state := valueString(row, "state")
		isMe := me != nil && ((me.ID > 0 && valueUint(row, "user", "id") == me.ID) || (me.Login != "" && asciiLower(name) == asciiLower(me.Login)))
		entry := PrReviewer{Name: name, Approved: state == "APPROVED", ChangesRequested: state == "CHANGES_REQUESTED", AvatarURL: valueStringOption(row, "user", "avatar_url"), IsMe: isMe}
		if at := valueStringOption(row, "submitted_at"); at != nil {
			time := providerTimestamp(*at)
			entry.ReviewedAt = &time
		}
		found := false
		for i, existing := range reviewers {
			if existing.Name == name {
				if state != "APPROVED" && state != "CHANGES_REQUESTED" && state != "DISMISSED" {
					entry.Approved = existing.Approved
					entry.ChangesRequested = existing.ChangesRequested
				}
				reviewers[i] = entry
				found = true
				break
			}
		}
		if !found {
			reviewers = append(reviewers, entry)
		}
	}
	for _, row := range valueArray(pr, "requested_reviewers") {
		name := valueString(row, "login")
		if name == "" {
			continue
		}
		seen := false
		for _, existing := range reviewers {
			if existing.Name == name {
				seen = true
				break
			}
		}
		if !seen {
			isMe := me != nil && ((me.ID > 0 && valueUint(row, "id") == me.ID) || (me.Login != "" && asciiLower(name) == asciiLower(me.Login)))
			reviewers = append(reviewers, PrReviewer{Name: name, Approved: false, AvatarURL: valueStringOption(row, "avatar_url"), IsMe: isMe})
		}
	}
	approved := []string{}
	for _, reviewer := range reviewers {
		if reviewer.Approved {
			approved = append(approved, reviewer.Name)
		}
	}
	summary := githubSummary(pr)
	stampGithubSummaryMe(&summary, pr, me)
	summary.CIStatus = ptr(ci.State)
	supported := true
	return PrDetail{PrSummary: summary, DescriptionMD: valueString(pr, "body"), Comments: comments, ApprovedBy: approved, Reviewers: reviewers, Mergeable: valueBool(pr, "mergeable"), MergeChecks: githubMergeChecks(pr), ReactionsSupported: &supported}, nil
}
func (g *Github) GetIssue(ctx context.Context, r RemoteRef, n uint64) (IssueLite, error) {
	value, err := g.value(ctx, "GET", fmt.Sprintf("%s/%d", githubIssuePath(r), n), nil, false)
	if err != nil {
		return IssueLite{}, err
	}
	return IssueLite{n, valueString(value, "title"), valueString(value, "body"), valueString(value, "html_url"), valueString(value, "state")}, nil
}
func (g *Github) CreatePR(ctx context.Context, r RemoteRef, request CreatePrRequest) (PrSummary, error) {
	body := map[string]any{"title": request.Title, "body": request.Description, "head": request.SourceBranch, "base": request.TargetBranch}
	if request.Draft != nil {
		body["draft"] = *request.Draft
	}
	value, err := g.value(ctx, "POST", githubPRPath(r), body, false)
	if err != nil {
		return PrSummary{}, err
	}
	summary := githubSummary(value)
	if request.Reviewers != nil && len(*request.Reviewers) > 0 {
		if err := g.ok(ctx, "POST", fmt.Sprintf("%s/%d/requested_reviewers", githubPRPath(r), summary.Number), map[string]any{"reviewers": *request.Reviewers}); err != nil {
			summary.ReviewerWarnings = append(summary.ReviewerWarnings, reviewerWarning(*request.Reviewers, err))
		}
	}
	return summary, nil
}
func (g *Github) UpdatePR(ctx context.Context, r RemoteRef, n uint64, request UpdatePrRequest) error {
	body := map[string]any{}
	if request.Title != nil {
		body["title"] = *request.Title
	}
	if request.Description != nil {
		body["body"] = *request.Description
	}
	if len(body) == 0 {
		return nil
	}
	return g.ok(ctx, "PATCH", fmt.Sprintf("%s/%d", githubPRPath(r), n), body)
}
func (g *Github) Comment(ctx context.Context, r RemoteRef, n uint64, c NewPrCommentRequest) (PrComment, error) {
	path := fmt.Sprintf("%s/%d/comments", githubIssuePath(r), n)
	body := map[string]any{"body": c.Body}
	if c.InReplyTo != nil {
		id, err := strconv.ParseUint(strings.TrimPrefix(*c.InReplyTo, "+"), 10, 64)
		if err != nil {
			return PrComment{}, invalid("bad comment id: " + *c.InReplyTo)
		}
		path = fmt.Sprintf("%s/%d/comments", githubPRPath(r), n)
		body["in_reply_to"] = id
		value, err := g.value(ctx, "POST", path, body, false)
		if err != nil {
			return PrComment{}, err
		}
		line, side, outdated := githubReviewAnchor(value)
		comment := githubComment(value, valueStringOption(value, "path"), line)
		comment.Side, comment.Outdated = side, outdated
		return comment, nil
	}
	if c.Path != nil && c.Line != nil {
		commit := ""
		if c.CommitID != nil && strings.TrimSpace(*c.CommitID) != "" {
			commit = *c.CommitID
		} else {
			value, err := g.prRaw(ctx, r, n)
			if err != nil {
				return PrComment{}, err
			}
			commit = valueString(value, "head", "sha")
		}
		side := "RIGHT"
		wireSide := "new"
		if c.Side != nil && *c.Side == "old" {
			side = "LEFT"
			wireSide = "old"
		}
		body = map[string]any{"body": c.Body, "commit_id": commit, "path": *c.Path, "line": *c.Line, "side": side}
		value, err := g.value(ctx, "POST", fmt.Sprintf("%s/%d/comments", githubPRPath(r), n), body, false)
		if err != nil {
			return PrComment{}, err
		}
		comment := githubComment(value, c.Path, c.Line)
		comment.Side = &wireSide
		return comment, nil
	}
	value, err := g.value(ctx, "POST", path, body, false)
	if err != nil {
		return PrComment{}, err
	}
	return githubComment(value, nil, nil), nil
}
func refuseGithubReviewSummary(commentID, verb string) error {
	if strings.HasPrefix(commentID, "review-") {
		return invalid("a GitHub review summary can't be " + verb + " from Otto — open the PR on GitHub")
	}
	return nil
}
func (g *Github) commentPath(ctx context.Context, r RemoteRef, n uint64, commentID string) (string, bool, error) {
	id, err := strconv.ParseUint(commentID, 10, 64)
	if err != nil {
		return "", false, invalid("bad comment id: " + commentID)
	}
	repo := fmt.Sprintf("/repos/%s/%s", r.Owner, r.Repo)
	reviewPath := fmt.Sprintf("%s/pulls/comments/%d", repo, id)
	value, err := g.value(ctx, "GET", reviewPath, nil, false)
	if err == nil {
		if strings.HasSuffix(valueString(value, "pull_request_url"), fmt.Sprintf("/pulls/%d", n)) {
			return reviewPath, true, nil
		}
	} else {
		var domain core.Error
		if !errors.As(err, &domain) || domain.Kind != core.NotFound {
			return "", false, err
		}
	}
	issuePath := fmt.Sprintf("%s/issues/comments/%d", repo, id)
	value, err = g.value(ctx, "GET", issuePath, nil, false)
	if err == nil {
		if strings.HasSuffix(valueString(value, "issue_url"), fmt.Sprintf("/issues/%d", n)) {
			return issuePath, false, nil
		}
		return "", false, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("comment %d is not on PR #%d", id, n)}
	}
	var domain core.Error
	if errors.As(err, &domain) && domain.Kind == core.NotFound {
		return "", false, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("comment %d is not on PR #%d", id, n)}
	}
	return "", false, err
}
func (g *Github) EditComment(ctx context.Context, r RemoteRef, n uint64, commentID, body string) (PrComment, error) {
	if err := refuseGithubReviewSummary(commentID, "edited"); err != nil {
		return PrComment{}, err
	}
	path, isReview, err := g.commentPath(ctx, r, n, commentID)
	if err != nil {
		return PrComment{}, err
	}
	value, err := g.value(ctx, "PATCH", path, map[string]any{"body": body}, false)
	if err != nil {
		return PrComment{}, err
	}
	var comment PrComment
	if isReview {
		line, side, outdated := githubReviewAnchor(value)
		comment = githubComment(value, valueStringOption(value, "path"), line)
		comment.Side, comment.Outdated = side, outdated
	} else {
		comment = githubComment(value, nil, nil)
	}
	comment.CanEdit = true
	g.InvalidateRepoReads(r)
	return comment, nil
}
func (g *Github) DeleteComment(ctx context.Context, r RemoteRef, n uint64, commentID string) error {
	if err := refuseGithubReviewSummary(commentID, "deleted"); err != nil {
		return err
	}
	path, _, err := g.commentPath(ctx, r, n, commentID)
	if err != nil {
		return err
	}
	if err := g.ok(ctx, "DELETE", path, nil); err != nil {
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func (g *Github) ResolvePRThread(ctx context.Context, r RemoteRef, n uint64, id string, resolved bool) error {
	verb := "unresolveReviewThread"
	if resolved {
		verb = "resolveReviewThread"
	}
	_, err := g.graphql(ctx, "mutation($id:ID!){"+verb+"(input:{threadId:$id}){thread{id}}}", map[string]any{"id": id})
	g.http.cache.Invalidate(g.threadsMemoURL(r, n))
	return err
}
func (g *Github) Approve(ctx context.Context, r RemoteRef, n uint64) error {
	if err := g.ok(ctx, "POST", fmt.Sprintf("%s/%d/reviews", githubPRPath(r), n), map[string]any{"event": "APPROVE"}); err != nil {
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func (g *Github) dismissOwnReview(ctx context.Context, r RemoteRef, n uint64, wantState string) error {
	what := "change request"
	if wantState == "APPROVED" {
		what = "approval"
	}
	me, err := g.me(ctx)
	if err != nil {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("could not tell which GitHub account this is (GET /user failed), so its %s cannot be found", what)}
	}
	reviews, err := g.rows(ctx, fmt.Sprintf("%s/%d/reviews?per_page=100", githubPRPath(r), n), false)
	if err != nil {
		return err
	}
	latestID := uint64(0)
	latestState := ""
	for _, row := range reviews {
		uid := valueUint(row, "user", "id")
		login := valueString(row, "user", "login")
		owns := (me.ID > 0 && uid == me.ID) || (me.Login != "" && asciiLower(login) == asciiLower(me.Login))
		if !owns {
			continue
		}
		st := valueString(row, "state")
		if st == "APPROVED" || st == "CHANGES_REQUESTED" || st == "DISMISSED" {
			latestID = valueUint(row, "id")
			latestState = st
		}
	}
	if latestID == 0 || latestState != wantState {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("you have no %s on this PR to withdraw", what)}
	}
	err = g.ok(ctx, "PUT", fmt.Sprintf("%s/%d/reviews/%d/dismissals", githubPRPath(r), n, latestID), map[string]any{
		"message": fmt.Sprintf("Withdrew my %s.", what),
		"event":   "DISMISS",
	})
	if err != nil {
		var domain core.Error
		if errors.As(err, &domain) && (domain.Kind == core.Forbidden || domain.Kind == core.Conflict || domain.Kind == core.NotFound) {
			return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("GitHub refused to dismiss your %s — withdrawing it is not supported on GitHub for this account (%s)", what, domain.Detail)}
		}
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func (g *Github) Unapprove(ctx context.Context, r RemoteRef, n uint64) error {
	return g.dismissOwnReview(ctx, r, n, "APPROVED")
}
func (g *Github) WithdrawRequestChanges(ctx context.Context, r RemoteRef, n uint64) error {
	return g.dismissOwnReview(ctx, r, n, "CHANGES_REQUESTED")
}
func (g *Github) MergePinned(ctx context.Context, r RemoteRef, n uint64, strategy string, deleteBranch bool, expected *string) error {
	if strategy != "merge" && strategy != "squash" && strategy != "rebase" {
		return invalid("unknown merge strategy")
	}
	headRef := ""
	if deleteBranch {
		value, err := g.prRaw(ctx, r, n)
		if err != nil {
			return err
		}
		if asciiLower(valueString(value, "head", "repo", "full_name")) == asciiLower(r.Owner+"/"+r.Repo) {
			headRef = valueString(value, "head", "ref")
		}
	}
	body := map[string]any{"merge_method": strategy}
	if expected != nil && strings.TrimSpace(*expected) != "" {
		body["sha"] = strings.TrimSpace(*expected)
	}
	if err := g.ok(ctx, "PUT", fmt.Sprintf("%s/%d/merge", githubPRPath(r), n), body); err != nil {
		return pinnedMergeError(err)
	}
	if headRef != "" {
		_ = g.ok(ctx, "DELETE", "/repos/"+r.Owner+"/"+r.Repo+"/git/refs/heads/"+encodeRefPath(headRef), nil)
	}
	return nil
}
func (g *Github) Decline(ctx context.Context, r RemoteRef, n uint64) error {
	return g.ok(ctx, "PATCH", fmt.Sprintf("%s/%d", githubPRPath(r), n), map[string]any{"state": "closed"})
}
func (g *Github) RequestChanges(ctx context.Context, r RemoteRef, n uint64, body *string) error {
	text := "Changes requested."
	if body != nil {
		text = *body
	}
	return g.ok(ctx, "POST", fmt.Sprintf("%s/%d/reviews", githubPRPath(r), n), map[string]any{"event": "REQUEST_CHANGES", "body": text})
}
func (g *Github) ListPRCommits(ctx context.Context, r RemoteRef, n uint64) ([]PrCommit, error) {
	rows, err := g.rows(ctx, fmt.Sprintf("%s/%d/commits?per_page=100", githubPRPath(r), n), true)
	if err != nil {
		return nil, err
	}
	result := []PrCommit{}
	for _, row := range rows {
		sha := valueString(row, "sha")
		message := valueString(row, "commit", "message")
		subject := strings.SplitN(message, "\n", 2)[0]
		subject = strings.TrimSuffix(subject, "\r")
		result = append(result, PrCommit{sha, limitProviderText(sha, 7), valueString(row, "commit", "author", "name"), providerTimestamp(valueString(row, "commit", "author", "date")), subject})
	}
	return result, nil
}
func (g *Github) ListCollaborators(ctx context.Context, r RemoteRef, q string) ([]Collaborator, error) {
	rows, err := g.rows(ctx, "/repos/"+r.Owner+"/"+r.Repo+"/collaborators?per_page=100", false)
	if err != nil {
		return nil, err
	}
	needle := asciiLower(q)
	result := []Collaborator{}
	for _, row := range rows {
		login, name := valueString(row, "login"), valueString(row, "name")
		if name == "" {
			name = login
		}
		if needle == "" || strings.Contains(asciiLower(login), needle) || strings.Contains(asciiLower(name), needle) {
			result = append(result, Collaborator{login, name})
		}
	}
	return result, nil
}
func (g *Github) VerifyToken(ctx context.Context) (TokenCheck, error) {
	req, err := g.request(ctx, "GET", "/user", nil)
	if err != nil {
		return TokenCheck{}, err
	}
	resp, err := g.http.Send(req)
	if err != nil {
		return TokenCheck{}, err
	}
	scopes := providerScopes(resp.Header)
	value, err := g.http.readValue(resp)
	if err != nil {
		return TokenCheck{}, err
	}
	return TokenCheck{valueString(value, "login"), scopes}, nil
}
func (g *Github) TokenExpiry(ctx context.Context) (*chronotime.Time, error) {
	req, err := g.request(ctx, "GET", "/user", nil)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.Send(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return parseGithubExpiry(resp.Header.Get("Github-Authentication-Token-Expiration")), nil
}
func parseGithubExpiry(raw string) *chronotime.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if at, err := chronotime.ParseRFC3339(raw); err == nil {
		return &at
	}
	if naive, ok := strings.CutSuffix(raw, " UTC"); ok {
		if at, err := chronotime.ParseRFC3339(strings.Replace(strings.TrimSpace(naive), " ", "T", 1) + "Z"); err == nil {
			return &at
		}
	}
	parts := strings.Split(raw, " ")
	if len(parts) == 3 && len(parts[2]) == 5 {
		offset := parts[2]
		if at, err := chronotime.ParseRFC3339(parts[0] + "T" + parts[1] + offset[:3] + ":" + offset[3:]); err == nil {
			return &at
		}
	}
	return nil
}
func (g *Github) ListRepos(ctx context.Context, namespace string, query *string) ([]RemoteRepoSummary, error) {
	return g.listReposViaInventory(ctx, namespace, query)
}
func githubChecksFromRuns(value any) []PrCheck {
	result := []PrCheck{}
	for _, run := range valueArray(value, "check_runs") {
		status, conclusion := valueString(run, "status"), valueString(run, "conclusion")
		state := "pending"
		switch conclusion {
		case "success", "neutral", "skipped":
			state = conclusion
		case "failure", "cancelled", "timed_out", "action_required", "startup_failure":
			state = "failure"
		case "stale":
			if status == "completed" {
				state = "failure"
			}
		}
		result = append(result, PrCheck{valueString(run, "name"), state, valueStringOption(run, "html_url"), valueStringOption(run, "started_at"), valueStringOption(run, "completed_at")})
	}
	return result
}
func githubChecksFromRunPages(pages []any) []PrCheck {
	result := []PrCheck{}
	read := uint64(0)
	for _, page := range pages {
		result = append(result, githubChecksFromRuns(page)...)
		read += uint64(len(valueArray(page, "check_runs")))
	}
	total := uint64(0)
	if len(pages) > 0 {
		total = valueUint(pages[0], "total_count")
	}
	if total > read {
		result = append(result, PrCheck{Name: fmt.Sprintf("%d more checks (not read)", total-read), State: "pending"})
	}
	return result
}
func githubChecksFromStatuses(statuses []any) []PrCheck {
	seen := map[string]bool{}
	result := []PrCheck{}
	for _, row := range statuses {
		name := valueString(row, "context")
		if seen[name] {
			continue
		}
		seen[name] = true
		state := "pending"
		switch valueString(row, "state") {
		case "success":
			state = "success"
		case "failure", "error":
			state = "failure"
		}
		result = append(result, PrCheck{Name: name, State: state, URL: valueStringOption(row, "target_url")})
	}
	return result
}
func CIFromChecks(rows []PrCheck) CIStatus {
	if len(rows) == 0 {
		return NoCIStatus()
	}
	ci := CIStatus{Total: uint32(len(rows))}
	for _, row := range rows {
		switch row.State {
		case "success", "neutral", "skipped":
			ci.Passed++
		case "failure":
			ci.Failed++
		}
		if ci.URL == nil && row.URL != nil {
			ci.URL = row.URL
		}
	}
	ci.State = "success"
	if ci.Failed > 0 {
		ci.State = "failure"
	} else if ci.Passed < ci.Total {
		ci.State = "pending"
	}
	return ci
}
func (g *Github) checkRows(ctx context.Context, r RemoteRef, sha string, cached, statuses bool) ([]PrCheck, error) {
	kind := "check-runs"
	if statuses {
		kind = "status"
	}
	req, err := g.request(ctx, "GET", fmt.Sprintf("/repos/%s/%s/commits/%s/%s?per_page=100", r.Owner, r.Repo, sha, kind), nil)
	if err != nil {
		return nil, err
	}
	raw, err := g.http.JSONPages(req, "Authorization", "Bearer "+g.token, cached)
	if err != nil {
		return nil, err
	}
	pages, err := valueRawRows(raw)
	if err != nil {
		return nil, err
	}
	if statuses {
		all := []any{}
		for _, page := range pages {
			all = append(all, valueArray(page, "statuses")...)
		}
		return githubChecksFromStatuses(all), nil
	}
	return githubChecksFromRunPages(pages), nil
}
func (g *Github) fetchCIForSHA(ctx context.Context, r RemoteRef, sha string) CIStatus {
	if sha == "" {
		return NoCIStatus()
	}
	var runs, statuses []PrCheck
	var runErr, statusErr error
	var jobs sync.WaitGroup
	jobs.Add(2)
	go func() { defer jobs.Done(); runs, runErr = g.checkRows(ctx, r, sha, true, false) }()
	go func() { defer jobs.Done(); statuses, statusErr = g.checkRows(ctx, r, sha, true, true) }()
	jobs.Wait()
	if runErr != nil && statusErr != nil {
		return NoCIStatus()
	}
	rows := []PrCheck{}
	if runErr == nil {
		rows = append(rows, runs...)
	}
	if statusErr == nil {
		rows = append(rows, statuses...)
	}
	return CIFromChecks(rows)
}
func (g *Github) CIStatus(ctx context.Context, r RemoteRef, n uint64) CIStatus {
	pr, err := g.prRaw(ctx, r, n)
	if err != nil {
		return NoCIStatus()
	}
	return g.fetchCIForSHA(ctx, r, valueString(pr, "head", "sha"))
}
func (g *Github) ListChecks(ctx context.Context, r RemoteRef, n uint64) ([]PrCheck, error) {
	pr, err := g.prRaw(ctx, r, n)
	if err != nil {
		return nil, err
	}
	sha := valueString(pr, "head", "sha")
	if sha == "" {
		return []PrCheck{}, nil
	}
	var runs, statuses []PrCheck
	var runErr, statusErr error
	var jobs sync.WaitGroup
	jobs.Add(2)
	go func() { defer jobs.Done(); runs, runErr = g.checkRows(ctx, r, sha, false, false) }()
	go func() { defer jobs.Done(); statuses, statusErr = g.checkRows(ctx, r, sha, false, true) }()
	jobs.Wait()
	if runErr != nil {
		return nil, runErr
	}
	if statusErr != nil && len(runs) == 0 {
		return nil, statusErr
	}
	if statusErr == nil {
		runs = append(runs, statuses...)
	}
	return runs, nil
}
func GithubDiffFromFiles(rows []any) DiffResponse {
	response := DiffResponse{Files: []FileDiff{}}
	for _, row := range rows {
		path, previous := valueString(row, "filename"), valueString(row, "previous_filename")
		status := "modified"
		switch valueString(row, "status") {
		case "added":
			status = "added"
		case "removed":
			status = "deleted"
		case "renamed":
			status = "renamed"
		case "copied":
			status = "copied"
		}
		var added, deleted *uint32
		if n := valueUintOption(row, "additions"); n != nil {
			value := uint32(*n)
			added = &value
		}
		if n := valueUintOption(row, "deletions"); n != nil {
			value := uint32(*n)
			deleted = &value
		}
		hunks := []Hunk{}
		var tooLarge *bool
		binary := false
		patch, hasPatch := valueAt(row, "patch").(string)
		a, d := uint32(0), uint32(0)
		if added != nil {
			a = *added
		}
		if deleted != nil {
			d = *deleted
		}
		if hasPatch {
			parsed := ParseDiff([]byte("diff --git a/x b/x\n"+patch), nil)
			if len(parsed.Files) > 0 {
				hunks = parsed.Files[0].Hunks
			}
		} else if a+d > 0 {
			tooLarge = truePtr()
		} else {
			binary = status == "modified"
		}
		if binary {
			added, deleted = nil, nil
		}
		var old *string
		if previous != "" {
			old = &previous
		}
		response.Files = append(response.Files, FileDiff{Path: path, OldPath: old, Language: language(path), Status: &status, Added: added, Deleted: deleted, Hunks: hunks, IsBinary: binary, TooLarge: tooLarge, HunksOmitted: tooLarge})
	}
	fillTotals(&response)
	return response
}
func (g *Github) GetPRDiff(ctx context.Context, r RemoteRef, n uint64) (DiffResponse, error) {
	req, err := g.request(ctx, "GET", fmt.Sprintf("%s/%d", githubPRPath(r), n), nil)
	if err != nil {
		return DiffResponse{}, err
	}
	req.Header.Set("Accept", "application/vnd.github.diff")
	text, err := g.http.Text(req)
	if err == nil {
		return ParseDiff([]byte(text), nil), nil
	}
	var domain core.Error
	fallback := errors.As(err, &domain) && (domain.Kind == core.Upstream || domain.Kind == core.Conflict) && (strings.HasPrefix(domain.Detail, "github 406") || strings.Contains(domain.Detail, "diff exceeded the maximum"))
	if !fallback {
		return DiffResponse{}, err
	}
	rows, err := g.rows(ctx, fmt.Sprintf("%s/%d/files?per_page=100", githubPRPath(r), n), false)
	if err != nil {
		return DiffResponse{}, err
	}
	diff := GithubDiffFromFiles(rows)
	if len(rows) >= 2000 {
		diff.Truncated = truePtr()
	}
	return diff, nil
}

// GitHub has no source summary/file optimization; the HTTP boundary falls back
// to the real full diff (or its files-API degradation), as the Rust trait does.
func (g *Github) GetPRDiffSummary(context.Context, RemoteRef, uint64) (*DiffResponse, error) {
	return nil, nil
}
func (g *Github) GetPRFileDiff(context.Context, RemoteRef, uint64, string, *string) (*DiffResponse, error) {
	return nil, nil
}

var _ GitProvider = (*Github)(nil)
var _ PRReviewerEditor = (*Github)(nil)
var _ PRCommentEditor = (*Github)(nil)
var _ PRReviewInboxLister = (*Github)(nil)
var _ PRReviewWithdrawer = (*Github)(nil)

func githubMergeChecks(pr any) []PrMergeCheck {
	if valueString(pr, "state") != "open" || valueStringOption(pr, "merged_at") != nil {
		return nil
	}
	mk := func(key, label string, passed bool, detail string) PrMergeCheck {
		var d *string
		if detail != "" {
			d = ptr(detail)
		}
		return PrMergeCheck{Key: key, Label: label, Passed: passed, Detail: d}
	}
	conflicts := func(passed bool) PrMergeCheck {
		detail := ""
		if !passed {
			detail = "Resolve the conflicts before merging"
		}
		return mk("conflicts", "No conflicts with the base branch", passed, detail)
	}
	rules := func(passed bool) PrMergeCheck {
		detail := ""
		if !passed {
			detail = "Required reviews or required checks are missing"
		}
		return mk("branch_protection", "Branch protection rules satisfied", passed, detail)
	}
	out := []PrMergeCheck{}
	if mergeable := valueBool(pr, "mergeable"); mergeable != nil {
		out = append(out, conflicts(*mergeable))
	}
	conflictKnown := len(out) > 0
	switch valueString(pr, "mergeable_state") {
	case "clean", "has_hooks":
		out = append(out, rules(true))
	case "unstable":
		out = append(out, rules(true), mk("checks", "All checks have passed", false, "Some non-required checks are failing or pending"))
	case "blocked":
		out = append(out, rules(false))
	case "behind":
		out = append(out, mk("up_to_date", "Up to date with the base branch", false, "The base branch has newer commits that must be merged in"))
	case "dirty":
		if !conflictKnown {
			out = append(out, conflicts(false))
		}
	case "draft":
		out = append(out, mk("draft", "Ready for review", false, "Draft pull requests must be marked ready before merging"))
	}
	return out
}

func stampGithubSummaryMe(summary *PrSummary, raw any, me *githubIdentity) {
	if me == nil {
		return
	}
	uid := valueUint(raw, "user", "id")
	login := valueString(raw, "user", "login")
	if (me.ID > 0 && uid == me.ID) || (me.Login != "" && asciiLower(login) == asciiLower(me.Login)) {
		summary.IsMine = true
	}
	if githubRequestedFrom(raw, me) {
		summary.AsksMe = true
	}
}

var _ PRCommentReactor = (*Github)(nil)

func githubReactionWire(key string) (string, error) {
	switch key {
	case "thumbs_up":
		return "+1", nil
	case "thumbs_down":
		return "-1", nil
	case "laugh", "confused", "heart", "hooray", "rocket", "eyes":
		return key, nil
	default:
		return "", ValidateReactionKey(key)
	}
}

func githubReactionKey(wire string) string {
	switch wire {
	case "+1":
		return "thumbs_up"
	case "-1":
		return "thumbs_down"
	case "laugh", "confused", "heart", "hooray", "rocket", "eyes":
		return wire
	default:
		return ""
	}
}

func (g *Github) SetCommentReaction(ctx context.Context, r RemoteRef, n uint64, cid, key string, on bool) ([]PrReaction, error) {
	wire, err := githubReactionWire(key)
	if err != nil {
		return nil, err
	}
	if err := refuseGithubReviewSummary(cid, "reacted to"); err != nil {
		return nil, err
	}
	commentBase, _, err := g.commentPath(ctx, r, n, cid)
	if err != nil {
		return nil, err
	}
	basePath := commentBase + "/reactions"
	me, _ := g.me(ctx)
	if on {
		if _, err := g.value(ctx, "POST", basePath, map[string]any{"content": wire}, false); err != nil {
			return nil, err
		}
	} else {
		rows, err := g.rows(ctx, basePath+"?per_page=100", false)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if valueString(row, "content") != wire {
				continue
			}
			isMine := me != nil && ((me.ID > 0 && valueUint(row, "user", "id") == me.ID) || (me.Login != "" && asciiLower(valueString(row, "user", "login")) == asciiLower(me.Login)))
			if isMine {
				rid := valueUint(row, "id")
				if rid > 0 {
					if err := g.ok(ctx, "DELETE", fmt.Sprintf("%s/%d", basePath, rid), nil); err != nil {
						return nil, err
					}
					break
				}
			}
		}
	}
	rows, err := g.rows(ctx, basePath+"?per_page=100", false)
	if err != nil {
		return nil, err
	}
	order := []string{}
	byKey := map[string]*PrReaction{}
	for _, row := range rows {
		k := githubReactionKey(valueString(row, "content"))
		if k == "" {
			continue
		}
		slot := byKey[k]
		if slot == nil {
			slot = &PrReaction{Key: k}
			byKey[k] = slot
			order = append(order, k)
		}
		slot.Count++
		if me != nil && ((me.ID > 0 && valueUint(row, "user", "id") == me.ID) || (me.Login != "" && asciiLower(valueString(row, "user", "login")) == asciiLower(me.Login))) {
			slot.Me = true
		}
	}
	out := make([]PrReaction, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out, nil
}

func githubReactionsFromRollup(row any) []PrReaction {
	roll := valueAt(row, "reactions")
	if roll == nil {
		return nil
	}
	keys := []struct{ key, wire string }{
		{"thumbs_up", "+1"}, {"thumbs_down", "-1"}, {"laugh", "laugh"},
		{"hooray", "hooray"}, {"confused", "confused"}, {"heart", "heart"},
		{"rocket", "rocket"}, {"eyes", "eyes"},
	}
	out := []PrReaction{}
	for _, item := range keys {
		if n := valueUint(roll, item.wire); n > 0 {
			out = append(out, PrReaction{Key: item.key, Count: uint32(n)})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (g *Github) stampGithubMyReactions(ctx context.Context, r RemoteRef, issue, review []PrComment, me *githubIdentity) {
	type target struct {
		list string
		c    *PrComment
	}
	var targets []target
	var collect func(list string, listPtr []PrComment)
	collect = func(list string, items []PrComment) {
		for i := range items {
			if len(items[i].Reactions) > 0 && len(targets) < 30 {
				targets = append(targets, target{list: list, c: &items[i]})
			}
			if len(items[i].Replies) > 0 {
				collect(list, items[i].Replies)
			}
		}
	}
	collect("issues", issue)
	collect("pulls", review)
	if len(targets) == 0 {
		return
	}
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, t := range targets {
		t := t
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			path := fmt.Sprintf("/repos/%s/%s/%s/comments/%s/reactions?per_page=100", r.Owner, r.Repo, t.list, t.c.ID)
			rows, err := g.rows(ctx, path, true)
			if err != nil {
				return
			}
			mine := map[string]bool{}
			for _, row := range rows {
				if (me.ID > 0 && valueUint(row, "user", "id") == me.ID) || (me.Login != "" && asciiLower(valueString(row, "user", "login")) == asciiLower(me.Login)) {
					if k := githubReactionKey(valueString(row, "content")); k != "" {
						mine[k] = true
					}
				}
			}
			for i := range t.c.Reactions {
				if mine[t.c.Reactions[i].Key] {
					t.c.Reactions[i].Me = true
				}
			}
		}()
	}
	wg.Wait()
}
