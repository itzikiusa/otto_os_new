package gitservice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/netguard"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Gitlab struct {
	http        *ProviderHTTP
	token, base string
}

func NewGitlab(token string, base *string, options ProviderHTTPOptions) *Gitlab {
	root := "https://gitlab.com"
	if base != nil {
		root = *base
	}
	options.SameOriginRedirects = true
	return &Gitlab{NewProviderHTTP("gitlab", options), token, strings.TrimRight(root, "/")}
}
func (g Gitlab) String() string   { return "Gitlab{token:REDACTED}" }
func (g Gitlab) GoString() string { return g.String() }
func (g *Gitlab) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, g.http.transportError(err)
		}
		input = bytes.NewReader(raw)
	}
	canonical, err := netguard.ParseURL(g.base + "/api/v4" + path)
	if err != nil {
		return nil, g.http.transportError(err)
	}
	req, err := http.NewRequestWithContext(ctx, method, canonical.String(), input)
	if err != nil {
		return nil, g.http.transportError(err)
	}
	req.Header.Set("PRIVATE-TOKEN", g.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
func gitlabProject(r RemoteRef) string { return percentEncode(r.Owner + "/" + r.Repo) }
func gitlabMRPath(r RemoteRef, tail string) string {
	return "/projects/" + gitlabProject(r) + "/merge_requests" + tail
}
func (g *Gitlab) value(ctx context.Context, method, path string, body any, cached bool) (any, error) {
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
func (g *Gitlab) ok(ctx context.Context, method, path string, body any) error {
	req, err := g.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	return g.http.OK(req)
}
func (g *Gitlab) rows(ctx context.Context, path string, cached bool) ([]any, error) {
	req, err := g.request(ctx, "GET", path, nil)
	if err != nil {
		return nil, err
	}
	raw, err := g.http.PaginateJSON(req, "PRIVATE-TOKEN", g.token, cached)
	if err != nil {
		return nil, err
	}
	return valueRawRows(raw)
}
func gitlabDiscussionID(id string) error {
	valid := len(id) > 0 && len(id) <= 64
	for _, c := range []byte(id) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			valid = false
		}
	}
	if !valid {
		return invalid(fmt.Sprintf("not a GitLab discussion id: %q", id))
	}
	return nil
}

func (g *Gitlab) resolveUser(ctx context.Context, name string) (*uint64, error) {
	headers := http.Header{}
	headers.Set("PRIVATE-TOKEN", g.token)
	key := "gitlab:" + providerPageKey(g.base+"/users?username="+percentEncode(name), headers)
	if body, ok := g.http.cache.lookup.get(key); ok {
		if id, err := strconv.ParseUint(body, 10, 64); err == nil && id > 0 {
			return &id, nil
		}
	}
	value, err := g.value(ctx, "GET", "/users?username="+percentEncode(name), nil, false)
	if err != nil {
		return nil, err
	}
	rows := valueArray(value)
	if len(rows) == 0 {
		return nil, nil
	}
	id := valueUint(rows[0], "id")
	if id == 0 {
		return nil, nil
	}
	g.http.cache.lookup.put(key, strconv.FormatUint(id, 10))
	return &id, nil
}
func gitlabSummary(value any) PrSummary {
	rawTitle := valueString(value, "title")
	draft := strings.HasPrefix(rawTitle, "Draft:") || strings.HasPrefix(rawTitle, "WIP:")
	title := rawTitle
	for _, prefix := range []string{"Draft:", "WIP:"} {
		if rest, ok := strings.CutPrefix(title, prefix); ok {
			title = strings.TrimLeftFunc(rest, unicode.IsSpace)
			break
		}
	}
	author := valueString(value, "author", "name")
	if author == "" {
		author = valueString(value, "author", "username")
	}
	labels := []string{}
	for _, label := range valueArray(value, "labels") {
		if text, ok := label.(string); ok {
			labels = append(labels, text)
		}
	}
	return PrSummary{Number: valueUint(value, "iid"), Title: title, Author: author, State: mapPRState(valueString(value, "state")), SourceBranch: valueString(value, "source_branch"), TargetBranch: valueString(value, "target_branch"), UpdatedAt: providerTimestamp(valueString(value, "updated_at")), CreatedAt: providerTimestampOpt(valueString(value, "created_at")), URL: valueString(value, "web_url"), Draft: &draft, Labels: labels, ReviewerWarnings: []string{}, HeadSHA: valueStringOption(value, "sha")}
}
func (g *Gitlab) ListPRs(ctx context.Context, r RemoteRef, state string, page, perPage uint32) (PrPage, error) {
	path := gitlabMRPath(r, fmt.Sprintf("?per_page=%d&page=%d", perPage, page))
	switch state {
	case "open":
		path += "&state=opened"
	case "merged":
		path += "&state=merged"
	case "declined":
		path += "&state=closed"
	case "all":
	default:
		return PrPage{}, invalid("bad pr state: " + state)
	}
	req, err := g.request(ctx, "GET", path, nil)
	if err != nil {
		return PrPage{}, err
	}
	var body string
	var next *string
	var pageErr error
	var meID uint64
	var jobs sync.WaitGroup
	jobs.Add(2)
	go func() {
		defer jobs.Done()
		body, next, pageErr = g.http.GetCachedPage(req)
	}()
	go func() {
		defer jobs.Done()
		meID, _ = g.meID(ctx)
	}()
	jobs.Wait()
	if pageErr != nil {
		return PrPage{}, pageErr
	}
	value, err := decodeProviderValue(json.RawMessage(body))
	if err != nil {
		return PrPage{}, g.http.transportError(err)
	}
	result := PrPage{Items: []PrSummary{}, HasMore: next != nil}
	for _, row := range valueArray(value) {
		summary := gitlabSummary(row)
		stampGitlabSummaryMe(&summary, row, meID)
		result.Items = append(result.Items, summary)
	}
	return result, nil
}
func (g *Gitlab) meID(ctx context.Context) (uint64, error) {
	headers := http.Header{}
	headers.Set("PRIVATE-TOKEN", g.token)
	key := "gitlab-me:" + providerPageKey(g.base+"/user", headers)
	if body, ok := g.http.cache.lookup.get(key); ok {
		if id, err := strconv.ParseUint(body, 10, 64); err == nil && id > 0 {
			return id, nil
		}
	}
	value, err := g.value(ctx, "GET", "/user", nil, false)
	if err != nil {
		return 0, core.Error{Kind: core.Conflict, Detail: "could not tell which GitLab account this is (GET /user failed), so the reviews requested from you cannot be listed"}
	}
	id := valueUint(value, "id")
	if id == 0 {
		return 0, core.Error{Kind: core.Conflict, Detail: "this GitLab account has no user id"}
	}
	g.http.cache.lookup.put(key, strconv.FormatUint(id, 10))
	return id, nil
}
func (g *Gitlab) ListReviewRequested(ctx context.Context, r RemoteRef, page, perPage uint32) (PrPage, error) {
	id, err := g.meID(ctx)
	if err != nil {
		return PrPage{}, err
	}
	req, err := g.request(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("?state=opened&reviewer_id=%d&per_page=%d&page=%d", id, perPage, page)), nil)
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
		summary := gitlabSummary(row)
		stampGitlabSummaryMe(&summary, row, id)
		result.Items = append(result.Items, summary)
	}
	return result, nil
}
func gitlabIsMe(meID uint64, user any) bool {
	return meID > 0 && valueUint(user, "id") == meID
}
func stampGitlabSummaryMe(summary *PrSummary, raw any, meID uint64) {
	if meID == 0 {
		return
	}
	if gitlabIsMe(meID, valueAt(raw, "author")) {
		summary.IsMine = true
	}
	for _, row := range valueArray(raw, "reviewers") {
		if gitlabIsMe(meID, row) {
			summary.AsksMe = true
			break
		}
	}
}
func (g *Gitlab) InvalidateRepoReads(r RemoteRef) {
	g.http.cache.Invalidate(g.base + "/api/v4" + gitlabMRPath(r, ""))
}
func (g *Gitlab) SetReviewers(ctx context.Context, r RemoteRef, n uint64, add, remove []string) error {
	path := gitlabMRPath(r, fmt.Sprintf("/%d", n))
	mr, err := g.value(ctx, "GET", path, nil, false)
	if err != nil {
		return err
	}
	current := valueArray(mr, "reviewers")
	unknown := []string{}
	addIDs := []uint64{}
	for _, name := range add {
		id, err := g.resolveUser(ctx, strings.TrimSpace(name))
		if err != nil {
			return err
		}
		if id == nil {
			unknown = append(unknown, name)
		} else {
			addIDs = append(addIDs, *id)
		}
	}
	removeIDs := map[uint64]bool{}
	for _, name := range remove {
		needle := asciiLower(strings.TrimSpace(name))
		matched := uint64(0)
		for _, row := range current {
			if asciiLower(valueString(row, "username")) == needle || asciiLower(valueString(row, "name")) == needle {
				matched = valueUint(row, "id")
				break
			}
		}
		if matched == 0 {
			unknown = append(unknown, name)
		} else {
			removeIDs[matched] = true
		}
	}
	if len(unknown) > 0 {
		return core.Error{Kind: core.Conflict, Detail: "no such reviewer: " + strings.Join(unknown, ", ")}
	}
	next := []uint64{}
	seen := map[uint64]bool{}
	for _, row := range current {
		if id := valueUint(row, "id"); id > 0 && !removeIDs[id] && !seen[id] {
			seen[id] = true
			next = append(next, id)
		}
	}
	for _, id := range addIDs {
		if !removeIDs[id] && !seen[id] {
			seen[id] = true
			next = append(next, id)
		}
	}
	if _, err := g.value(ctx, "PUT", path, map[string]any{"reviewer_ids": next}, false); err != nil {
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func gitlabNote(value any, id *string) PrComment {
	path := valueStringOption(value, "position", "new_path")
	if path == nil {
		path = valueStringOption(value, "position", "old_path")
	}
	var line *uint32
	var side *string
	if n := valueUintOption(value, "position", "new_line"); n != nil {
		v := uint32(*n)
		line = &v
		side = ptr("new")
	} else if n := valueUintOption(value, "position", "old_line"); n != nil {
		v := uint32(*n)
		line = &v
		side = ptr("old")
	}
	resolved := false
	if b := valueBool(value, "resolved"); b != nil {
		resolved = *b
	}
	identifier := strconv.FormatUint(valueUint(value, "id"), 10)
	if id != nil {
		identifier = *id
	}
	return PrComment{ID: identifier, Author: valueString(value, "author", "name"), Body: valueString(value, "body"), Path: path, Line: line, CreatedAt: providerTimestamp(valueString(value, "created_at")), Replies: []PrComment{}, Resolved: resolved, Side: side}
}
func (g *Gitlab) GetPR(ctx context.Context, r RemoteRef, n uint64) (PrDetail, error) {
	var mr, approvals any
	var discussions []any
	var mrErr, discussionErr, approvalErr error
	var meID uint64
	var ci CIStatus
	var jobs sync.WaitGroup
	jobs.Add(5)
	go func() {
		defer jobs.Done()
		meID, _ = g.meID(ctx)
	}()
	go func() {
		defer jobs.Done()
		mr, mrErr = g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d", n)), nil, true)
	}()
	go func() {
		defer jobs.Done()
		discussions, discussionErr = g.rows(ctx, gitlabMRPath(r, fmt.Sprintf("/%d/discussions?per_page=100", n)), true)
	}()
	go func() {
		defer jobs.Done()
		approvals, approvalErr = g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d/approvals", n)), nil, true)
	}()
	go func() { defer jobs.Done(); ci = g.CIStatus(ctx, r, n) }()
	jobs.Wait()
	if mrErr != nil {
		return PrDetail{}, mrErr
	}
	if discussionErr != nil {
		return PrDetail{}, discussionErr
	}
	canReactTrue := true
	comments := []PrComment{}
	noteIDs := [][]uint64{}
	for _, discussion := range discussions {
		notes := []any{}
		for _, note := range valueArray(discussion, "notes") {
			system := valueBool(note, "system")
			if system == nil || !*system {
				notes = append(notes, note)
			}
		}
		if len(notes) == 0 {
			continue
		}
		id := valueString(discussion, "id")
		head := gitlabNote(notes[0], &id)
		head.CanEdit = gitlabIsMe(meID, valueAt(notes[0], "author"))
		head.CanReact = &canReactTrue
		if resolvable := valueBool(notes[0], "resolvable"); resolvable != nil && *resolvable {
			head.ThreadID = &id
		}
		ids := []uint64{valueUint(notes[0], "id")}
		for _, note := range notes[1:] {
			reply := gitlabNote(note, nil)
			reply.CanEdit = gitlabIsMe(meID, valueAt(note, "author"))
			reply.CanReact = &canReactTrue
			head.Replies = append(head.Replies, reply)
			ids = append(ids, valueUint(note, "id"))
		}
		comments = append(comments, head)
		noteIDs = append(noteIDs, ids)
	}
	if len(comments) > 0 {
		g.fillGitlabReactions(ctx, r, n, comments, noteIDs, meID)
	}
	approved := []string{}
	reviewers := []PrReviewer{}
	seenReviewers := map[string]bool{}
	if approvalErr == nil {
		for _, row := range valueArray(approvals, "approved_by") {
			name := valueString(row, "user", "name")
			username := valueString(row, "user", "username")
			if name == "" {
				name = username
			}
			if name != "" {
				approved = append(approved, name)
				reviewers = append(reviewers, PrReviewer{Name: name, Approved: true, AvatarURL: valueStringOption(row, "user", "avatar_url"), IsMe: gitlabIsMe(meID, valueAt(row, "user"))})
				seenReviewers[strings.ToLower(name)] = true
				if username != "" {
					seenReviewers[strings.ToLower(username)] = true
				}
			}
		}
	}
	for _, row := range valueArray(mr, "reviewers") {
		name := valueString(row, "name")
		username := valueString(row, "username")
		if name == "" {
			name = username
		}
		if name == "" {
			continue
		}
		if seenReviewers[strings.ToLower(name)] || (username != "" && seenReviewers[strings.ToLower(username)]) {
			continue
		}
		seenReviewers[strings.ToLower(name)] = true
		if username != "" {
			seenReviewers[strings.ToLower(username)] = true
		}
		reviewers = append(reviewers, PrReviewer{Name: name, Approved: false, AvatarURL: valueStringOption(row, "avatar_url"), IsMe: gitlabIsMe(meID, row)})
	}
	var mergeable *bool
	switch valueString(mr, "merge_status") {
	case "can_be_merged":
		value := true
		mergeable = &value
	case "cannot_be_merged":
		value := false
		mergeable = &value
	}
	summary := gitlabSummary(mr)
	stampGitlabSummaryMe(&summary, mr, meID)
	summary.CIStatus = ptr(ci.State)
	supported := true
	return PrDetail{PrSummary: summary, DescriptionMD: valueString(mr, "description"), Comments: comments, ApprovedBy: approved, Reviewers: reviewers, Mergeable: mergeable, MergeChecks: gitlabMergeChecks(mr), ReactionsSupported: &supported}, nil
}
func (g *Gitlab) GetIssue(context.Context, RemoteRef, uint64) (IssueLite, error) {
	return IssueLite{}, invalid("fetching issues is only supported for GitHub")
}
func (g *Gitlab) GetPRDiff(ctx context.Context, r RemoteRef, n uint64) (DiffResponse, error) {
	value, err := g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d/changes", n)), nil, false)
	if err != nil {
		return DiffResponse{}, err
	}
	diff := DiffResponse{Files: []FileDiff{}}
	for _, row := range valueArray(value, "changes") {
		newPath, oldPath, text := valueString(row, "new_path"), valueString(row, "old_path"), valueString(row, "diff")
		renamed := oldPath != newPath && oldPath != ""
		if b := valueBool(row, "renamed_file"); b != nil && *b {
			renamed = true
		}
		binary := text == "" || strings.HasPrefix(text, "Binary files") || strings.Contains(text, "GIT binary patch")
		hunks := []Hunk{}
		if !binary {
			parsed := ParseDiff([]byte("diff --git a/x b/x\n"+text), nil)
			if len(parsed.Files) > 0 {
				hunks = parsed.Files[0].Hunks
			}
		}
		status := "modified"
		if flag := valueBool(row, "new_file"); flag != nil && *flag {
			status = "added"
		} else if flag := valueBool(row, "deleted_file"); flag != nil && *flag {
			status = "deleted"
		} else if renamed {
			status = "renamed"
		}
		var old *string
		if renamed {
			old = &oldPath
		}
		file := FileDiff{Path: newPath, OldPath: old, IsBinary: binary && text != "", Hunks: hunks, Status: &status}
		if !file.IsBinary {
			added, deleted := uint32(0), uint32(0)
			for _, hunk := range hunks {
				for _, line := range hunk.Lines {
					switch line.Origin {
					case "add":
						added++
					case "del":
						deleted++
					}
				}
			}
			file.Added, file.Deleted = &added, &deleted
		}
		diff.Files = append(diff.Files, file)
	}
	if overflow := valueBool(value, "overflow"); overflow != nil && *overflow {
		diff.Truncated = truePtr()
	}
	fillTotals(&diff)
	return diff, nil
}
func (g *Gitlab) GetPRDiffSummary(context.Context, RemoteRef, uint64) (*DiffResponse, error) {
	return nil, nil
}
func (g *Gitlab) GetPRFileDiff(context.Context, RemoteRef, uint64, string, *string) (*DiffResponse, error) {
	return nil, nil
}
func (g *Gitlab) CreatePR(ctx context.Context, r RemoteRef, req CreatePrRequest) (PrSummary, error) {
	ids := []uint64{}
	warnings := []string{}
	if req.Reviewers != nil {
		for _, name := range *req.Reviewers {
			id, err := g.resolveUser(ctx, name)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("could not request reviewer %s: %v", name, err))
			} else if id == nil {
				warnings = append(warnings, "could not request reviewer "+name+": no such user")
			} else {
				ids = append(ids, *id)
			}
		}
	}
	title := req.Title
	if req.Draft != nil && *req.Draft && !strings.HasPrefix(title, "Draft:") {
		title = "Draft: " + title
	}
	body := map[string]any{"title": title, "description": req.Description, "source_branch": req.SourceBranch, "target_branch": req.TargetBranch}
	if len(ids) > 0 {
		body["reviewer_ids"] = ids
	}
	value, err := g.value(ctx, "POST", gitlabMRPath(r, ""), body, false)
	if err != nil {
		return PrSummary{}, err
	}
	summary := gitlabSummary(value)
	summary.ReviewerWarnings = warnings
	return summary, nil
}
func (g *Gitlab) UpdatePR(ctx context.Context, r RemoteRef, n uint64, req UpdatePrRequest) error {
	body := map[string]any{}
	if req.Title != nil {
		body["title"] = *req.Title
	}
	if req.Description != nil {
		body["description"] = *req.Description
	}
	if len(body) == 0 {
		return nil
	}
	return g.ok(ctx, "PUT", gitlabMRPath(r, fmt.Sprintf("/%d", n)), body)
}
func gitlabTextPosition(c NewPrCommentRequest, path string, line uint32, mr any) map[string]any {
	position := map[string]any{"position_type": "text", "base_sha": valueString(mr, "diff_refs", "base_sha"), "start_sha": valueString(mr, "diff_refs", "start_sha"), "head_sha": valueString(mr, "diff_refs", "head_sha"), "old_path": path, "new_path": path}
	if c.Side != nil && *c.Side == "old" {
		position["old_line"] = line
	} else {
		position["new_line"] = line
		if c.OldLine != nil {
			position["old_line"] = *c.OldLine
		}
	}
	return position
}
func (g *Gitlab) Comment(ctx context.Context, r RemoteRef, n uint64, c NewPrCommentRequest) (PrComment, error) {
	if c.InReplyTo != nil {
		if err := gitlabDiscussionID(*c.InReplyTo); err != nil {
			return PrComment{}, err
		}
		value, err := g.value(ctx, "POST", gitlabMRPath(r, fmt.Sprintf("/%d/discussions/%s/notes", n, *c.InReplyTo)), map[string]any{"body": c.Body}, false)
		if err != nil {
			return PrComment{}, err
		}
		return gitlabNote(value, nil), nil
	}
	if c.Path != nil && c.Line != nil {
		mr, err := g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d", n)), nil, false)
		if err != nil {
			return PrComment{}, err
		}
		value, err := g.value(ctx, "POST", gitlabMRPath(r, fmt.Sprintf("/%d/discussions", n)), map[string]any{"body": c.Body, "position": gitlabTextPosition(c, *c.Path, *c.Line, mr)}, false)
		if err != nil {
			return PrComment{}, err
		}
		id := valueStringOption(value, "id")
		note := value
		notes := valueArray(value, "notes")
		if len(notes) > 0 {
			note = notes[0]
		}
		return gitlabNote(note, id), nil
	}
	value, err := g.value(ctx, "POST", gitlabMRPath(r, fmt.Sprintf("/%d/notes", n)), map[string]any{"body": c.Body}, false)
	if err != nil {
		return PrComment{}, err
	}
	return gitlabNote(value, nil), nil
}
func (g *Gitlab) noteID(ctx context.Context, r RemoteRef, n uint64, commentID string) (uint64, bool, error) {
	if id, err := strconv.ParseUint(commentID, 10, 64); err == nil {
		return id, false, nil
	}
	if err := gitlabDiscussionID(commentID); err != nil {
		return 0, false, err
	}
	value, err := g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d/discussions/%s", n, commentID)), nil, false)
	if err != nil {
		return 0, false, err
	}
	for _, note := range valueArray(value, "notes") {
		if sys := valueBool(note, "system"); sys != nil && *sys {
			continue
		}
		if id := valueUint(note, "id"); id > 0 {
			return id, true, nil
		}
	}
	return 0, false, core.Error{Kind: core.NotFound, Detail: "no note in discussion " + commentID}
}
func (g *Gitlab) EditComment(ctx context.Context, r RemoteRef, n uint64, commentID, body string) (PrComment, error) {
	note, keepDisc, err := g.noteID(ctx, r, n, commentID)
	if err != nil {
		return PrComment{}, err
	}
	value, err := g.value(ctx, "PUT", gitlabMRPath(r, fmt.Sprintf("/%d/notes/%d", n, note)), map[string]any{"body": body}, false)
	if err != nil {
		return PrComment{}, err
	}
	var keepID *string
	if keepDisc {
		keepID = &commentID
	}
	comment := gitlabNote(value, keepID)
	comment.CanEdit = true
	g.InvalidateRepoReads(r)
	return comment, nil
}
func (g *Gitlab) DeleteComment(ctx context.Context, r RemoteRef, n uint64, commentID string) error {
	note, _, err := g.noteID(ctx, r, n, commentID)
	if err != nil {
		return err
	}
	if err := g.ok(ctx, "DELETE", gitlabMRPath(r, fmt.Sprintf("/%d/notes/%d", n, note)), nil); err != nil {
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func (g *Gitlab) ResolvePRThread(ctx context.Context, r RemoteRef, n uint64, id string, resolved bool) error {
	if err := gitlabDiscussionID(id); err != nil {
		return err
	}
	return g.ok(ctx, "PUT", gitlabMRPath(r, fmt.Sprintf("/%d/discussions/%s?resolved=%t", n, id, resolved)), nil)
}
func (g *Gitlab) Approve(ctx context.Context, r RemoteRef, n uint64) error {
	if err := g.ok(ctx, "POST", gitlabMRPath(r, fmt.Sprintf("/%d/approve", n)), nil); err != nil {
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func (g *Gitlab) Unapprove(ctx context.Context, r RemoteRef, n uint64) error {
	if err := g.ok(ctx, "POST", gitlabMRPath(r, fmt.Sprintf("/%d/unapprove", n)), nil); err != nil {
		return err
	}
	g.InvalidateRepoReads(r)
	return nil
}
func (g *Gitlab) WithdrawRequestChanges(context.Context, RemoteRef, uint64) error {
	return core.Error{Kind: core.Conflict, Detail: "withdrawing change requests is not supported on GitLab"}
}
func (g *Gitlab) mrUncached(ctx context.Context, r RemoteRef, n uint64) (any, error) {
	return g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d?include_rebase_in_progress=true", n)), nil, false)
}
func (g *Gitlab) waitForRebase(ctx context.Context, r RemoteRef, n uint64) (*string, error) {
	for i := 0; i < 60; i++ {
		if i > 0 {
			if err := g.http.sleep(ctx, time.Second); err != nil {
				return nil, g.http.transportError(err)
			}
		}
		mr, err := g.mrUncached(ctx, r, n)
		if err != nil {
			return nil, err
		}
		if active := valueBool(mr, "rebase_in_progress"); active != nil && *active {
			continue
		}
		if failure := valueStringOption(mr, "merge_error"); failure != nil {
			return nil, core.Error{Kind: core.Conflict, Detail: "GitLab rebase failed: " + *failure}
		}
		return valueStringOption(mr, "sha"), nil
	}
	return nil, core.Error{Kind: core.Conflict, Detail: "GitLab rebase did not finish within 60s — merge again once it has"}
}
func (g *Gitlab) MergePinned(ctx context.Context, r RemoteRef, n uint64, strategy string, deleteSource bool, expected *string) error {
	if strategy != "merge" && strategy != "squash" && strategy != "rebase" {
		return invalid("unknown merge strategy")
	}
	var pin *string
	if expected != nil && strings.TrimSpace(*expected) != "" {
		pin = ptr(strings.TrimSpace(*expected))
	}
	mergeSHA := pin
	if strategy == "rebase" {
		if pin != nil {
			mr, err := g.mrUncached(ctx, r, n)
			if err != nil {
				return err
			}
			if err = CheckPRHead(valueStringOption(mr, "sha"), *pin); err != nil {
				return err
			}
		}
		if err := g.ok(ctx, "PUT", gitlabMRPath(r, fmt.Sprintf("/%d/rebase", n)), nil); err != nil {
			return err
		}
		rebased, err := g.waitForRebase(ctx, r, n)
		if err != nil {
			return err
		}
		if pin != nil {
			mergeSHA = rebased
		}
	}
	body := map[string]any{"squash": strategy == "squash", "should_remove_source_branch": deleteSource}
	if mergeSHA != nil {
		body["sha"] = *mergeSHA
	}
	return pinnedMergeError(g.ok(ctx, "PUT", gitlabMRPath(r, fmt.Sprintf("/%d/merge", n)), body))
}
func (g *Gitlab) Decline(ctx context.Context, r RemoteRef, n uint64) error {
	return g.ok(ctx, "PUT", gitlabMRPath(r, fmt.Sprintf("/%d", n)), map[string]any{"state_event": "close"})
}
func (g *Gitlab) RequestChanges(ctx context.Context, r RemoteRef, n uint64, body *string) error {
	text := "Changes requested."
	if body != nil {
		text = *body
	}
	return g.ok(ctx, "POST", gitlabMRPath(r, fmt.Sprintf("/%d/notes", n)), map[string]any{"body": text})
}
func (g *Gitlab) ListPRCommits(ctx context.Context, r RemoteRef, n uint64) ([]PrCommit, error) {
	rows, err := g.rows(ctx, gitlabMRPath(r, fmt.Sprintf("/%d/commits?per_page=100", n)), true)
	if err != nil {
		return nil, err
	}
	result := []PrCommit{}
	for _, row := range rows {
		result = append(result, PrCommit{valueString(row, "id"), valueString(row, "short_id"), valueString(row, "author_name"), providerTimestamp(valueString(row, "created_at")), valueString(row, "title")})
	}
	return result, nil
}
func (g *Gitlab) ListCollaborators(ctx context.Context, r RemoteRef, q string) ([]Collaborator, error) {
	path := "/projects/" + gitlabProject(r) + "/members/all?per_page=100"
	if q != "" {
		path += "&query=" + percentEncode(q)
	}
	rows, err := g.rows(ctx, path, true)
	if err != nil {
		return nil, err
	}
	result := []Collaborator{}
	for _, row := range rows {
		name, display := valueString(row, "username"), valueString(row, "name")
		if display == "" {
			display = name
		}
		result = append(result, Collaborator{name, display})
	}
	return result, nil
}
func (g *Gitlab) VerifyToken(ctx context.Context) (TokenCheck, error) {
	value, err := g.value(ctx, "GET", "/user", nil, false)
	if err != nil {
		return TokenCheck{}, err
	}
	return TokenCheck{valueString(value, "username"), []string{}}, nil
}
func gitlabRepoSummary(value any) RemoteRepoSummary {
	name := valueString(value, "name")
	if name == "" {
		name = valueString(value, "path")
	}
	return RemoteRepoSummary{valueString(value, "path_with_namespace"), name, valueString(value, "http_url_to_repo"), valueString(value, "ssh_url_to_repo"), valueString(value, "description"), valueString(value, "visibility") != "public", valueString(value, "last_activity_at")}
}
func (g *Gitlab) ListRepos(ctx context.Context, namespace string, query *string) ([]RemoteRepoSummary, error) {
	encoded := percentEncode(namespace)
	path := "/groups/" + encoded + "/projects?per_page=50&order_by=last_activity_at"
	if query != nil && *query != "" {
		path += "&search=" + percentEncode(*query)
	}
	value, err := g.value(ctx, "GET", path, nil, false)
	if err != nil {
		path = "/users/" + encoded + "/projects?per_page=50"
		if query != nil && *query != "" {
			path += "&search=" + percentEncode(*query)
		}
		value, err = g.value(ctx, "GET", path, nil, false)
	}
	if err != nil {
		return nil, err
	}
	result := []RemoteRepoSummary{}
	for _, row := range valueArray(value) {
		result = append(result, gitlabRepoSummary(row))
	}
	return result, nil
}
func (g *Gitlab) CIStatus(ctx context.Context, r RemoteRef, n uint64) CIStatus {
	value, err := g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d/pipelines?per_page=5", n)), nil, true)
	if err != nil {
		return NoCIStatus()
	}
	rows := valueArray(value)
	if len(rows) == 0 {
		return NoCIStatus()
	}
	latest := rows[0]
	ci := CIStatus{Total: 1, URL: valueStringOption(latest, "web_url"), State: "none"}
	switch valueString(latest, "status") {
	case "success", "skipped":
		ci.State = "success"
		ci.Passed = 1
	case "failed", "canceled":
		ci.State = "failure"
		ci.Failed = 1
	case "created", "pending", "running", "waiting_for_resource", "preparing", "manual", "scheduled":
		ci.State = "pending"
	}
	return ci
}
func (g *Gitlab) ListChecks(ctx context.Context, r RemoteRef, n uint64) ([]PrCheck, error) {
	value, err := g.value(ctx, "GET", gitlabMRPath(r, fmt.Sprintf("/%d/pipelines?per_page=5", n)), nil, false)
	if err != nil {
		return nil, err
	}
	pipelines := valueArray(value)
	if len(pipelines) == 0 || valueUint(pipelines[0], "id") == 0 {
		return []PrCheck{}, nil
	}
	jobs, err := g.value(ctx, "GET", fmt.Sprintf("/projects/%s/pipelines/%d/jobs?per_page=100", gitlabProject(r), valueUint(pipelines[0], "id")), nil, false)
	if err != nil {
		return nil, err
	}
	result := []PrCheck{}
	for _, job := range valueArray(jobs) {
		state := "pending"
		switch valueString(job, "status") {
		case "success":
			state = "success"
		case "failed", "canceled":
			state = "failure"
		case "skipped":
			state = "skipped"
		}
		result = append(result, PrCheck{valueString(job, "name"), state, valueStringOption(job, "web_url"), valueStringOption(job, "started_at"), valueStringOption(job, "finished_at")})
	}
	return result, nil
}
func (g *Gitlab) TokenExpiry(ctx context.Context) (*chronotime.Time, error) {
	value, err := g.value(ctx, "GET", "/personal_access_tokens/self", nil, false)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(valueString(value, "expires_at"))
	if raw == "" {
		return nil, nil
	}
	if at, err := chronotime.ParseRFC3339(raw); err == nil {
		return &at, nil
	}
	if at, err := chronotime.ParseRFC3339(raw + "T23:59:59Z"); err == nil {
		return &at, nil
	}
	return nil, nil
}

var _ GitProvider = (*Gitlab)(nil)
var _ PRReviewerEditor = (*Gitlab)(nil)
var _ PRCommentEditor = (*Gitlab)(nil)
var _ PRReviewInboxLister = (*Gitlab)(nil)
var _ PRReviewWithdrawer = (*Gitlab)(nil)

func gitlabMergeChecks(mr any) []PrMergeCheck {
	if valueString(mr, "state") != "opened" {
		return nil
	}
	mk := func(key, label string, passed bool, detail string) PrMergeCheck {
		var d *string
		if detail != "" {
			d = ptr(detail)
		}
		return PrMergeCheck{Key: key, Label: label, Passed: passed, Detail: d}
	}
	out := []PrMergeCheck{}
	status := valueString(mr, "detailed_merge_status")
	if resolved := valueBool(mr, "blocking_discussions_resolved"); resolved != nil {
		out = append(out, mk("discussions", "All threads resolved", *resolved, ""))
	} else if status == "discussions_not_resolved" {
		out = append(out, mk("discussions", "All threads resolved", false, ""))
	}
	switch status {
	case "mergeable":
		out = append(out, mk("mergeable", "Ready to merge", true, ""))
	case "not_approved":
		out = append(out, mk("approvals", "All required approvals given", false, ""))
	case "ci_must_pass":
		out = append(out, mk("pipeline", "Pipeline succeeded", false, ""))
	case "ci_still_running":
		out = append(out, mk("pipeline", "Pipeline succeeded", false, "Still running"))
	case "draft_status":
		out = append(out, mk("draft", "Not a draft", false, ""))
	case "conflict":
		out = append(out, mk("conflicts", "No merge conflicts", false, ""))
	case "need_rebase":
		out = append(out, mk("rebase", "Rebased onto the target branch", false, ""))
	case "requested_changes":
		out = append(out, mk("no_changes_requested", "No changes requested", false, ""))
	case "blocked_status":
		out = append(out, mk("dependencies", "No blocking merge requests", false, ""))
	case "external_status_checks":
		out = append(out, mk("status_checks", "External status checks passed", false, ""))
	case "jira_association_missing":
		out = append(out, mk("jira", "Linked to a Jira issue", false, ""))
	}
	return out
}

func gitlabAwardKeyMap(name string) string {
	switch name {
	case "thumbsup":
		return "thumbs_up"
	case "thumbsdown":
		return "thumbs_down"
	case "laughing":
		return "laugh"
	case "tada":
		return "hooray"
	case "confused", "heart", "rocket", "eyes":
		return name
	default:
		return ""
	}
}

func (g *Gitlab) fillGitlabReactions(ctx context.Context, r RemoteRef, n uint64, comments []PrComment, noteIDs [][]uint64, meID uint64) {
	type target struct {
		noteID uint64
		c      *PrComment
	}
	var targets []target
	for i := range comments {
		if i >= len(noteIDs) {
			break
		}
		ids := noteIDs[i]
		if len(ids) > 0 && ids[0] > 0 && len(targets) < 30 {
			targets = append(targets, target{noteID: ids[0], c: &comments[i]})
		}
		for j := range comments[i].Replies {
			if j+1 < len(ids) && ids[j+1] > 0 && len(targets) < 30 {
				targets = append(targets, target{noteID: ids[j+1], c: &comments[i].Replies[j]})
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	sem := make(chan struct{}, 12)
	var wg sync.WaitGroup
	for _, t := range targets {
		t := t
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			path := gitlabMRPath(r, fmt.Sprintf("/%d/notes/%d/award_emoji?per_page=100", n, t.noteID))
			rows, err := g.rows(ctx, path, true)
			if err != nil || len(rows) == 0 {
				return
			}
			order := []string{}
			byKey := map[string]*PrReaction{}
			for _, row := range rows {
				k := gitlabAwardKeyMap(valueString(row, "name"))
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
				if gitlabIsMe(meID, valueAt(row, "user")) {
					slot.Me = true
				}
			}
			if len(order) > 0 {
				out := make([]PrReaction, 0, len(order))
				for _, k := range order {
					out = append(out, *byKey[k])
				}
				t.c.Reactions = out
			}
		}()
	}
	wg.Wait()
}

var _ PRCommentReactor = (*Gitlab)(nil)

func gitlabAwardName(key string) (string, error) {
	switch key {
	case "thumbs_up":
		return "thumbsup", nil
	case "thumbs_down":
		return "thumbsdown", nil
	case "laugh":
		return "laughing", nil
	case "hooray":
		return "tada", nil
	case "confused", "heart", "rocket", "eyes":
		return key, nil
	default:
		return "", ValidateReactionKey(key)
	}
}

func (g *Gitlab) SetCommentReaction(ctx context.Context, r RemoteRef, n uint64, cid, key string, on bool) ([]PrReaction, error) {
	award, err := gitlabAwardName(key)
	if err != nil {
		return nil, err
	}
	note, _, err := g.noteID(ctx, r, n, cid)
	if err != nil {
		return nil, err
	}
	basePath := gitlabMRPath(r, fmt.Sprintf("/%d/notes/%d/award_emoji", n, note))
	meID, meErr := g.meID(ctx)
	if on {
		if err := g.ok(ctx, "POST", basePath, map[string]any{"name": award}); err != nil {
			if !strings.Contains(strings.ToLower(err.Error()), "already been taken") {
				return nil, err
			}
		}
	} else {
		if meErr != nil || meID == 0 {
			return nil, core.Error{Kind: core.Conflict, Detail: "could not tell which GitLab account this is (GET /user failed), so your reaction cannot be found"}
		}
		rows, err := g.rows(ctx, basePath+"?per_page=100", false)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if valueString(row, "name") != award || !gitlabIsMe(meID, valueAt(row, "user")) {
				continue
			}
			if aid := valueUint(row, "id"); aid > 0 {
				if err := g.ok(ctx, "DELETE", fmt.Sprintf("%s/%d", basePath, aid), nil); err != nil {
					return nil, err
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
		k := gitlabAwardKeyMap(valueString(row, "name"))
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
		if gitlabIsMe(meID, valueAt(row, "user")) {
			slot.Me = true
		}
	}
	out := make([]PrReaction, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	g.InvalidateRepoReads(r)
	return out, nil
}
