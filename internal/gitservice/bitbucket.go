package gitservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"otto/internal/chronotime"
	"otto/internal/core"
	"strconv"
	"strings"
	"sync"
	"time"
)

const bitbucketBase = "https://api.bitbucket.org/2.0"

type Bitbucket struct {
	http                  *ProviderHTTP
	username, token, base string
}

func NewBitbucket(username, token string, options ProviderHTTPOptions) *Bitbucket {
	return newBitbucketWithBase(username, token, bitbucketBase, options)
}
func newBitbucketWithBase(username, token, base string, options ProviderHTTPOptions) *Bitbucket {
	return &Bitbucket{NewProviderHTTP("bitbucket", options), username, token, strings.TrimRight(base, "/")}
}
func (b Bitbucket) String() string   { return "Bitbucket{token:REDACTED}" }
func (b Bitbucket) GoString() string { return b.String() }
func bitbucketPRPath(r RemoteRef, tail string) string {
	return "/repositories/" + r.Owner + "/" + r.Repo + "/pullrequests" + tail
}
func (b *Bitbucket) url(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	return b.base + path
}
func (b *Bitbucket) request(ctx context.Context, method, path string, bearer bool, body any) (*http.Request, error) {
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, b.http.transportError(err)
		}
		input = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.url(path), input)
	if err != nil {
		return nil, b.http.transportError(err)
	}
	req.Header.Set("Accept", "application/json")
	if bearer {
		req.Header.Set("Authorization", "Bearer "+b.token)
	} else {
		req.SetBasicAuth(b.username, b.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
func (b *Bitbucket) send(ctx context.Context, method, path string, body any) (response *http.Response, resultErr error) {
	if !providerRead(method) {
		defer func() {
			if resultErr != nil {
				b.http.cache.Invalidate(b.url(path))
			}
		}()
	}
	req, err := b.request(ctx, method, path, false, body)
	if err != nil {
		return nil, err
	}
	resp, err := b.http.SendRaw(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		resp.Body.Close()
		req, err = b.request(ctx, method, path, true, body)
		if err != nil {
			return nil, err
		}
		resp, err = b.http.SendRaw(req)
		if err != nil {
			return nil, err
		}
	}
	return b.http.IntoResult(resp)
}
func (b *Bitbucket) readValue(resp *http.Response) (any, error) {
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "bitbucket decode: " + err.Error()}
	}
	value, err := decodeProviderValue(data)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: "bitbucket decode: " + err.Error()}
	}
	return value, nil
}
func (b *Bitbucket) value(ctx context.Context, method, path string, body any, cached bool) (any, error) {
	if !cached {
		resp, err := b.send(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
		return b.readValue(resp)
	}
	req, err := b.request(ctx, "GET", path, false, nil)
	if err != nil {
		return nil, err
	}
	raw, err := b.http.GetCachedJSON(req)
	var domain core.Error
	if errors.As(err, &domain) && domain.Kind == core.Forbidden {
		req, err = b.request(ctx, "GET", path, true, nil)
		if err != nil {
			return nil, err
		}
		raw, err = b.http.GetCachedJSON(req)
	}
	if err != nil {
		return nil, err
	}
	value, err := decodeProviderValue(raw)
	if err != nil {
		return nil, b.http.transportError(err)
	}
	return value, nil
}
func (b *Bitbucket) text(ctx context.Context, path string) (string, error) {
	resp, err := b.send(ctx, "GET", path, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", core.Error{Kind: core.Upstream, Detail: "bitbucket read: " + err.Error()}
	}
	return lossyUTF8(data), nil
}
func (b *Bitbucket) ok(ctx context.Context, method, path string, body any) error {
	resp, err := b.send(ctx, method, path, body)
	if resp != nil {
		resp.Body.Close()
	}
	return err
}
func (b *Bitbucket) rows(ctx context.Context, path string, cached bool) ([]any, error) {
	origin, _ := url.Parse(b.url(path))
	page, err := b.value(ctx, "GET", path, nil, cached)
	if err != nil {
		return nil, err
	}
	result := []any{}
	for fetched := 1; fetched <= 20; fetched++ {
		result = append(result, valueArray(page, "values")...)
		next, ok := valueAt(page, "next").(string)
		if !ok || fetched >= 20 || !ProviderSameOrigin(origin, b.url(next)) {
			break
		}
		page, err = b.value(ctx, "GET", next, nil, cached)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
func bitbucketSummary(value any) PrSummary {
	author := valueString(value, "author", "display_name")
	if author == "" {
		author = valueString(value, "author", "nickname")
	}
	draft := false
	if v := valueBool(value, "draft"); v != nil {
		draft = *v
	}
	return PrSummary{Number: valueUint(value, "id"), Title: valueString(value, "title"), Author: author, State: mapPRState(valueString(value, "state")), SourceBranch: valueString(value, "source", "branch", "name"), TargetBranch: valueString(value, "destination", "branch", "name"), UpdatedAt: providerTimestamp(valueString(value, "updated_on")), CreatedAt: providerTimestampOpt(valueString(value, "created_on")), URL: valueString(value, "links", "html", "href"), Draft: &draft, Labels: []string{}, ReviewerWarnings: []string{}, HeadSHA: valueStringOption(value, "source", "commit", "hash"), Review: bitbucketReviewSummary(value)}
}
func bitbucketReviewSummary(value any) *PrReviewSummary {
	people := valueArray(value, "participants")
	var approvals uint32
	changesRequested := false
	hasReviewer := false
	for _, row := range people {
		if v := valueBool(row, "approved"); v != nil && *v {
			approvals++
		}
		if strings.EqualFold(valueString(row, "state"), "changes_requested") {
			changesRequested = true
		}
		if strings.EqualFold(valueString(row, "role"), "REVIEWER") {
			hasReviewer = true
		}
	}
	if changesRequested {
		return &PrReviewSummary{Status: "changes_requested", Approvals: approvals}
	}
	if approvals > 0 {
		return &PrReviewSummary{Status: "approved", Approvals: approvals}
	}
	if hasReviewer {
		return &PrReviewSummary{Status: "waiting", Approvals: 0}
	}
	return nil
}
func (b *Bitbucket) ListPRs(ctx context.Context, r RemoteRef, state string, page, perPage uint32) (PrPage, error) {
	states := []string{}
	switch state {
	case "open":
		states = []string{"OPEN"}
	case "merged":
		states = []string{"MERGED"}
	case "declined":
		states = []string{"DECLINED", "SUPERSEDED"}
	case "all":
		states = []string{"OPEN", "MERGED", "DECLINED", "SUPERSEDED"}
	default:
		return PrPage{}, invalid("bad pr state: " + state)
	}
	path := bitbucketPRPath(r, fmt.Sprintf("?pagelen=%d&page=%d&fields=%%2Bvalues.participants", perPage, page))
	for _, state := range states {
		path += "&state=" + state
	}
	var value any
	var pageErr error
	var me *bitbucketIdentity
	var jobs sync.WaitGroup
	jobs.Add(2)
	go func() {
		defer jobs.Done()
		value, pageErr = b.value(ctx, "GET", path, nil, true)
	}()
	go func() {
		defer jobs.Done()
		me, _ = b.me(ctx)
	}()
	jobs.Wait()
	if pageErr != nil {
		return PrPage{}, pageErr
	}
	_, hasMore := valueAt(value, "next").(string)
	result := PrPage{Items: []PrSummary{}, HasMore: hasMore}
	for _, row := range valueArray(value, "values") {
		summary := bitbucketSummary(row)
		stampBitbucketSummaryMe(&summary, row, me)
		result.Items = append(result.Items, summary)
	}
	return result, nil
}

type bitbucketIdentity struct {
	UUID      string `json:"uuid"`
	AccountID string `json:"account_id"`
}

func bitbucketIsMe(me *bitbucketIdentity, user any) bool {
	if me == nil {
		return false
	}
	if me.UUID != "" && strings.EqualFold(strings.TrimSpace(valueString(user, "uuid")), me.UUID) {
		return true
	}
	return me.AccountID != "" && strings.TrimSpace(valueString(user, "account_id")) == me.AccountID
}

func stampBitbucketSummaryMe(summary *PrSummary, raw any, me *bitbucketIdentity) {
	if me == nil {
		return
	}
	if bitbucketIsMe(me, valueAt(raw, "author")) {
		summary.IsMine = true
	}
	for _, row := range valueArray(raw, "participants") {
		if !strings.EqualFold(valueString(row, "role"), "REVIEWER") {
			continue
		}
		if v := valueBool(row, "approved"); v != nil && *v {
			continue
		}
		if strings.EqualFold(valueString(row, "state"), "changes_requested") {
			continue
		}
		if bitbucketIsMe(me, valueAt(row, "user")) {
			summary.AsksMe = true
			break
		}
	}
}

func (b *Bitbucket) me(ctx context.Context) (*bitbucketIdentity, error) {
	req, err := b.request(ctx, "GET", "/user", false, nil)
	if err != nil {
		return nil, err
	}
	key := "bitbucket-me:" + providerPageKey(b.url("/user"), req.Header)
	if body, ok := b.http.cache.lookup.get(key); ok {
		var id bitbucketIdentity
		if json.Unmarshal([]byte(body), &id) == nil && (id.UUID != "" || id.AccountID != "") {
			return &id, nil
		}
	}
	value, err := b.value(ctx, "GET", "/user", nil, false)
	if err != nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "could not tell which Bitbucket account this is (GET /user failed), so the reviews requested from you cannot be listed"}
	}
	id := bitbucketIdentity{
		UUID:      strings.TrimSpace(valueString(value, "uuid")),
		AccountID: strings.TrimSpace(valueString(value, "account_id")),
	}
	if id.UUID == "" && id.AccountID == "" {
		return nil, core.Error{Kind: core.Conflict, Detail: "this Bitbucket account has no user id"}
	}
	if raw, err := json.Marshal(id); err == nil {
		b.http.cache.lookup.put(key, string(raw))
	}
	return &id, nil
}
func (b *Bitbucket) reviewQuery(ctx context.Context) (string, *bitbucketIdentity, error) {
	me, err := b.me(ctx)
	if err != nil {
		return "", nil, err
	}
	field, id := "uuid", me.UUID
	if id == "" {
		field, id = "account_id", me.AccountID
	}
	id = strings.ReplaceAll(id, `"`, "")
	return fmt.Sprintf(`reviewers.%s="%s" AND state="OPEN"`, field, id), me, nil
}
func (b *Bitbucket) ListReviewRequested(ctx context.Context, r RemoteRef, page, perPage uint32) (PrPage, error) {
	q, me, err := b.reviewQuery(ctx)
	if err != nil {
		return PrPage{}, err
	}
	path := bitbucketPRPath(r, fmt.Sprintf("?pagelen=%d&page=%d&q=%s", perPage, page, url.QueryEscape(q)))
	value, err := b.value(ctx, "GET", path, nil, true)
	if err != nil {
		return PrPage{}, err
	}
	result := PrPage{Items: []PrSummary{}, HasMore: valueString(value, "next") != ""}
	for _, row := range valueArray(value, "values") {
		summary := bitbucketSummary(row)
		stampBitbucketSummaryMe(&summary, row, me)
		result.Items = append(result.Items, summary)
	}
	return result, nil
}
func (b *Bitbucket) InvalidateRepoReads(r RemoteRef) {
	b.http.cache.Invalidate(b.url(bitbucketPRPath(r, "")))
}
func (b *Bitbucket) SetReviewers(ctx context.Context, r RemoteRef, n uint64, add, remove []string) error {
	path := bitbucketPRPath(r, fmt.Sprintf("/%d", n))
	pr, err := b.value(ctx, "GET", path, nil, false)
	if err != nil {
		return err
	}
	current := valueArray(pr, "reviewers")
	var members []bitbucketMember
	if len(add) > 0 {
		members, err = b.workspaceMembers(ctx, r.Owner)
		if err != nil {
			return err
		}
	}
	onPR := make([]bitbucketMember, 0, len(current))
	for _, row := range current {
		onPR = append(onPR, bitbucketMember{
			UUID:        valueString(row, "uuid"),
			Nickname:    valueString(row, "nickname"),
			DisplayName: valueString(row, "display_name"),
		})
	}
	unknown := []string{}
	resolve := func(names []string, pool []bitbucketMember) []string {
		out := []string{}
		for _, name := range names {
			needle := asciiLower(strings.TrimSpace(name))
			matched := ""
			for _, m := range pool {
				if m.UUID != "" && (asciiLower(m.Nickname) == needle || asciiLower(m.DisplayName) == needle || m.UUID == name) {
					matched = m.UUID
					break
				}
			}
			if matched == "" {
				unknown = append(unknown, name)
			} else {
				out = append(out, matched)
			}
		}
		return out
	}
	addIDs := resolve(add, members)
	removeSet := map[string]bool{}
	for _, id := range resolve(remove, onPR) {
		removeSet[id] = true
	}
	if len(unknown) > 0 {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("no such reviewer in %s: %s", r.Owner, strings.Join(unknown, ", "))}
	}
	next := []map[string]string{}
	seen := map[string]bool{}
	for _, m := range onPR {
		if m.UUID != "" && !removeSet[m.UUID] && !seen[m.UUID] {
			seen[m.UUID] = true
			next = append(next, map[string]string{"uuid": m.UUID})
		}
	}
	for _, id := range addIDs {
		if !removeSet[id] && !seen[id] {
			seen[id] = true
			next = append(next, map[string]string{"uuid": id})
		}
	}
	if err := b.ok(ctx, "PUT", path, map[string]any{"reviewers": next}); err != nil {
		return err
	}
	b.InvalidateRepoReads(r)
	return nil
}
func bitbucketComment(value any) PrComment {
	var line *uint32
	var side *string
	if n := valueUintOption(value, "inline", "to"); n != nil {
		v := uint32(*n)
		line = &v
		side = ptr("new")
	} else if n := valueUintOption(value, "inline", "from"); n != nil {
		v := uint32(*n)
		line = &v
		side = ptr("old")
	}
	outdated := false
	if v := valueBool(value, "inline", "outdated"); v != nil {
		outdated = *v
	}
	return PrComment{ID: strconv.FormatUint(valueUint(value, "id"), 10), Author: valueString(value, "user", "display_name"), Body: valueString(value, "content", "raw"), Path: valueStringOption(value, "inline", "path"), Line: line, CreatedAt: providerTimestamp(valueString(value, "created_on")), Replies: []PrComment{}, Resolved: valueAt(value, "resolution") != nil, Side: side, Outdated: outdated}
}
func (b *Bitbucket) GetPR(ctx context.Context, r RemoteRef, n uint64) (PrDetail, error) {
	var pr any
	var rows []any
	var prErr, commentErr error
	var me *bitbucketIdentity
	var rules *bitbucketRules
	var openTasks *uint32
	var jobs sync.WaitGroup
	jobs.Add(5)
	go func() {
		defer jobs.Done()
		me, _ = b.me(ctx)
	}()
	go func() {
		defer jobs.Done()
		pr, prErr = b.value(ctx, "GET", bitbucketPRPath(r, fmt.Sprintf("/%d", n)), nil, true)
	}()
	go func() {
		defer jobs.Done()
		rows, commentErr = b.rows(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/comments?pagelen=100", n)), true)
	}()
	go func() {
		defer jobs.Done()
		rules = b.mergeRules(ctx, r)
	}()
	go func() {
		defer jobs.Done()
		openTasks = b.prOpenTasks(ctx, r, n)
	}()
	jobs.Wait()
	if prErr != nil {
		return PrDetail{}, prErr
	}
	if commentErr != nil {
		return PrDetail{}, commentErr
	}
	top := []PrComment{}
	type reply struct {
		parent  string
		comment PrComment
	}
	replies := []reply{}
	for _, row := range rows {
		if deleted := valueBool(row, "deleted"); deleted != nil && *deleted {
			continue
		}
		canReactFalse := false
		comment := bitbucketComment(row)
		comment.CanEdit = bitbucketIsMe(me, valueAt(row, "user"))
		comment.CanReact = &canReactFalse
		if parent := valueUintOption(row, "parent", "id"); parent != nil {
			replies = append(replies, reply{strconv.FormatUint(*parent, 10), comment})
		} else {
			top = append(top, comment)
		}
	}
	for _, row := range replies {
		found := false
		for i := range top {
			if top[i].ID == row.parent {
				top[i].Replies = append(top[i].Replies, row.comment)
				found = true
				break
			}
		}
		if !found {
			top = append(top, row.comment)
		}
	}
	for i := range top {
		top[i].ThreadID = ptr(top[i].ID)
	}
	approved := []string{}
	reviewers := []PrReviewer{}
	for _, row := range valueArray(pr, "participants") {
		name := valueString(row, "user", "display_name")
		isApproved := false
		if value := valueBool(row, "approved"); value != nil {
			isApproved = *value
		}
		changesRequested := strings.EqualFold(valueString(row, "state"), "changes_requested")
		isReviewer := strings.EqualFold(valueString(row, "role"), "REVIEWER")
		if isApproved {
			approved = append(approved, name)
		}
		if !isReviewer && !isApproved && !changesRequested {
			continue
		}
		reviewer := PrReviewer{Name: name, Approved: isApproved, ChangesRequested: changesRequested, AvatarURL: valueStringOption(row, "user", "links", "avatar", "href"), IsMe: bitbucketIsMe(me, valueAt(row, "user"))}
		if raw := valueStringOption(row, "participated_on"); raw != nil {
			at := providerTimestamp(*raw)
			reviewer.ReviewedAt = &at
		}
		reviewers = append(reviewers, reviewer)
	}
	description := valueString(pr, "description")
	if description == "" {
		description = valueString(pr, "summary", "raw")
	}
	ci := b.CIStatus(ctx, r, n)
	summary := bitbucketSummary(pr)
	stampBitbucketSummaryMe(&summary, pr, me)
	summary.CIStatus = ptr(ci.State)
	supported := false
	var checks []PrMergeCheck
	if summary.State == "open" {
		checks = bitbucketMergeChecks(rules, summary.TargetBranch, pr, ci, openTasks)
	}
	return PrDetail{PrSummary: summary, DescriptionMD: description, Comments: top, ApprovedBy: approved, Reviewers: reviewers, MergeChecks: checks, ReactionsSupported: &supported}, nil
}
func (b *Bitbucket) GetIssue(context.Context, RemoteRef, uint64) (IssueLite, error) {
	return IssueLite{}, invalid("fetching issues is only supported for GitHub")
}
func (b *Bitbucket) GetPRDiff(ctx context.Context, r RemoteRef, n uint64) (DiffResponse, error) {
	text, err := b.text(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/diff", n)))
	if err != nil {
		return DiffResponse{}, err
	}
	return ParseDiff([]byte(text), nil), nil
}
func bitbucketDiffstat(row any) FileDiff {
	side := func(key string) *string {
		value, ok := valueAt(row, key, "path").(string)
		if !ok {
			return nil
		}
		return &value
	}
	old, newPath := side("old"), side("new")
	status := "modified"
	switch valueString(row, "status") {
	case "added":
		status = "added"
	case "removed":
		status = "deleted"
	case "renamed":
		status = "renamed"
	}
	path := ""
	if newPath != nil {
		path = *newPath
	} else if old != nil {
		path = *old
	}
	var oldPath *string
	if status == "renamed" && old != nil && *old != path {
		oldPath = old
	}
	var added, deleted *uint32
	if n := valueUintOption(row, "lines_added"); n != nil {
		value := uint32(*n)
		added = &value
	}
	if n := valueUintOption(row, "lines_removed"); n != nil {
		value := uint32(*n)
		deleted = &value
	}
	return FileDiff{Path: path, OldPath: oldPath, Language: language(path), Status: &status, Added: added, Deleted: deleted, Hunks: []Hunk{}, HunksOmitted: truePtr()}
}
func (b *Bitbucket) GetPRDiffSummary(ctx context.Context, r RemoteRef, n uint64) (*DiffResponse, error) {
	first := bitbucketPRPath(r, fmt.Sprintf("/%d/diffstat?pagelen=500", n))
	origin, _ := url.Parse(b.url(first))
	page, err := b.value(ctx, "GET", first, nil, false)
	if err != nil {
		return nil, err
	}
	diff := DiffResponse{Files: []FileDiff{}}
	for fetched := 1; fetched <= 40; fetched++ {
		for _, row := range valueArray(page, "values") {
			diff.Files = append(diff.Files, bitbucketDiffstat(row))
		}
		next, ok := valueAt(page, "next").(string)
		if !ok {
			break
		}
		if fetched >= 40 || !ProviderSameOrigin(origin, b.url(next)) {
			diff.Truncated = truePtr()
			break
		}
		page, err = b.value(ctx, "GET", next, nil, true)
		if err != nil {
			return nil, err
		}
	}
	fillTotals(&diff)
	return &diff, nil
}
func (b *Bitbucket) GetPRFileDiff(ctx context.Context, r RemoteRef, n uint64, path string, oldPath *string) (*DiffResponse, error) {
	query := "path=" + percentEncode(path)
	if oldPath != nil && *oldPath != "" && *oldPath != path {
		query += "&path=" + percentEncode(*oldPath)
	}
	text, err := b.text(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/diff?%s", n, query)))
	if err != nil {
		return nil, err
	}
	diff := ParseDiff([]byte(text), nil)
	return &diff, nil
}

type bitbucketMember struct {
	UUID        string `json:"uuid"`
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
}

func (b *Bitbucket) workspaceMembers(ctx context.Context, workspace string) ([]bitbucketMember, error) {
	path := "/workspaces/" + workspace + "/members?pagelen=100"
	req, err := b.request(ctx, "GET", path, false, nil)
	if err != nil {
		return nil, err
	}
	key := "bitbucket:" + providerPageKey(b.url(path), req.Header)
	if body, ok := b.http.cache.lookup.get(key); ok {
		var members []bitbucketMember
		if json.Unmarshal([]byte(body), &members) == nil {
			return members, nil
		}
	}
	rows, err := b.rows(ctx, path, true)
	if err != nil {
		return nil, err
	}
	members := []bitbucketMember{}
	for _, row := range rows {
		members = append(members, bitbucketMember{valueString(row, "user", "uuid"), valueString(row, "user", "nickname"), valueString(row, "user", "display_name")})
	}
	if body, err := json.Marshal(members); err == nil {
		b.http.cache.lookup.put(key, string(body))
	}
	return members, nil
}
func (b *Bitbucket) CreatePR(ctx context.Context, r RemoteRef, req CreatePrRequest) (PrSummary, error) {
	ids := []string{}
	warnings := []string{}
	if req.Reviewers != nil && len(*req.Reviewers) > 0 {
		members, err := b.workspaceMembers(ctx, r.Owner)
		if err != nil {
			warnings = append(warnings, reviewerWarning(*req.Reviewers, err))
		} else {
			for _, name := range *req.Reviewers {
				needle := asciiLower(name)
				found := false
				for _, member := range members {
					if asciiLower(member.Nickname) == needle || asciiLower(member.DisplayName) == needle || member.UUID == name {
						ids = append(ids, member.UUID)
						found = true
						break
					}
				}
				if !found {
					warnings = append(warnings, "could not request reviewer "+name+": not a member of "+r.Owner)
				}
			}
		}
	}
	body := map[string]any{"title": req.Title, "description": req.Description, "source": map[string]any{"branch": map[string]any{"name": req.SourceBranch}}, "destination": map[string]any{"branch": map[string]any{"name": req.TargetBranch}}}
	if req.Draft != nil {
		body["draft"] = *req.Draft
	}
	if len(ids) > 0 {
		reviewers := []map[string]string{}
		for _, id := range ids {
			reviewers = append(reviewers, map[string]string{"uuid": id})
		}
		body["reviewers"] = reviewers
	}
	value, err := b.value(ctx, "POST", bitbucketPRPath(r, ""), body, false)
	if err != nil {
		return PrSummary{}, err
	}
	summary := bitbucketSummary(value)
	summary.ReviewerWarnings = warnings
	return summary, nil
}
func (b *Bitbucket) UpdatePR(ctx context.Context, r RemoteRef, n uint64, req UpdatePrRequest) error {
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
	return b.ok(ctx, "PUT", bitbucketPRPath(r, fmt.Sprintf("/%d", n)), body)
}
func (b *Bitbucket) Comment(ctx context.Context, r RemoteRef, n uint64, c NewPrCommentRequest) (PrComment, error) {
	body := map[string]any{"content": map[string]string{"raw": c.Body}}
	if c.Path != nil {
		inline := map[string]any{"path": *c.Path}
		if c.Line != nil {
			key := "to"
			if c.Side != nil && *c.Side == "old" {
				key = "from"
			}
			inline[key] = *c.Line
		}
		body["inline"] = inline
	}
	if c.InReplyTo != nil {
		id, err := strconv.ParseUint(strings.TrimPrefix(*c.InReplyTo, "+"), 10, 64)
		if err != nil {
			return PrComment{}, invalid("bad comment id: " + *c.InReplyTo)
		}
		body["parent"] = map[string]any{"id": id}
	}
	value, err := b.value(ctx, "POST", bitbucketPRPath(r, fmt.Sprintf("/%d/comments", n)), body, false)
	if err != nil {
		return PrComment{}, err
	}
	return bitbucketComment(value), nil
}
func bitbucketCommentPath(r RemoteRef, n uint64, commentID string) (string, error) {
	id, err := strconv.ParseUint(commentID, 10, 64)
	if err != nil {
		return "", invalid("bad comment id: " + commentID)
	}
	return bitbucketPRPath(r, fmt.Sprintf("/%d/comments/%d", n, id)), nil
}
func (b *Bitbucket) EditComment(ctx context.Context, r RemoteRef, n uint64, commentID, body string) (PrComment, error) {
	path, err := bitbucketCommentPath(r, n, commentID)
	if err != nil {
		return PrComment{}, err
	}
	value, err := b.value(ctx, "PUT", path, map[string]any{"content": map[string]any{"raw": body}}, false)
	if err != nil {
		return PrComment{}, err
	}
	comment := bitbucketComment(value)
	comment.CanEdit = true
	b.InvalidateRepoReads(r)
	return comment, nil
}
func (b *Bitbucket) DeleteComment(ctx context.Context, r RemoteRef, n uint64, commentID string) error {
	path, err := bitbucketCommentPath(r, n, commentID)
	if err != nil {
		return err
	}
	if err := b.ok(ctx, "DELETE", path, nil); err != nil {
		return err
	}
	b.InvalidateRepoReads(r)
	return nil
}
func (b *Bitbucket) ResolvePRThread(ctx context.Context, r RemoteRef, n uint64, id string, resolved bool) error {
	number, err := strconv.ParseUint(strings.TrimPrefix(id, "+"), 10, 64)
	if err != nil {
		return invalid("bad comment id: " + id)
	}
	method := "DELETE"
	if resolved {
		method = "POST"
	}
	return b.ok(ctx, method, bitbucketPRPath(r, fmt.Sprintf("/%d/comments/%d/resolve", n, number)), nil)
}
func (b *Bitbucket) Approve(ctx context.Context, r RemoteRef, n uint64) error {
	if err := b.ok(ctx, "POST", bitbucketPRPath(r, fmt.Sprintf("/%d/approve", n)), nil); err != nil {
		return err
	}
	b.InvalidateRepoReads(r)
	return nil
}
func (b *Bitbucket) Unapprove(ctx context.Context, r RemoteRef, n uint64) error {
	if err := b.ok(ctx, "DELETE", bitbucketPRPath(r, fmt.Sprintf("/%d/approve", n)), nil); err != nil {
		return err
	}
	b.InvalidateRepoReads(r)
	return nil
}
func (b *Bitbucket) WithdrawRequestChanges(ctx context.Context, r RemoteRef, n uint64) error {
	if err := b.ok(ctx, "DELETE", bitbucketPRPath(r, fmt.Sprintf("/%d/request-changes", n)), nil); err != nil {
		return err
	}
	b.InvalidateRepoReads(r)
	return nil
}
func (b *Bitbucket) MergePinned(ctx context.Context, r RemoteRef, n uint64, strategy string, deleteSource bool, expected *string) error {
	if expected != nil && strings.TrimSpace(*expected) != "" {
		value, err := b.value(ctx, "GET", bitbucketPRPath(r, fmt.Sprintf("/%d", n)), nil, false)
		if err != nil {
			return err
		}
		if err = CheckPRHead(valueStringOption(value, "source", "commit", "hash"), strings.TrimSpace(*expected)); err != nil {
			return err
		}
	}
	return b.mergePolling(ctx, r, n, strategy, deleteSource, 2*time.Second, 60*time.Second)
}
func bitbucketMergePending() error {
	return core.Error{Kind: core.Conflict, Detail: "Bitbucket accepted the merge but hasn't finished it yet. Refresh the PR in a moment."}
}
func (b *Bitbucket) mergePolling(ctx context.Context, r RemoteRef, n uint64, strategy string, deleteSource bool, interval, budget time.Duration) error {
	wireStrategy := ""
	switch strategy {
	case "merge":
		wireStrategy = "merge_commit"
	case "squash":
		wireStrategy = "squash"
	case "rebase":
		wireStrategy = "fast_forward"
	default:
		return invalid("unknown merge strategy")
	}
	path := bitbucketPRPath(r, fmt.Sprintf("/%d/merge", n))
	resp, err := b.send(ctx, "POST", path, map[string]any{"merge_strategy": wireStrategy, "close_source_branch": deleteSource})
	if err != nil {
		return err
	}
	accepted := resp.StatusCode == 202
	location := resp.Header.Get("Location")
	resp.Body.Close()
	if !accepted {
		return nil
	}
	mergeURL, _ := url.Parse(b.url(path))
	var taskURL *url.URL
	if mergeURL != nil && location != "" {
		if parsed, err := url.Parse(location); err == nil {
			taskURL = mergeURL.ResolveReference(parsed)
		}
	}
	if taskURL == nil || !ProviderSameOrigin(mergeURL, taskURL.String()) {
		return bitbucketMergePending()
	}
	deadline := time.Now().Add(budget)
	for {
		if err = b.http.sleep(ctx, interval); err != nil {
			return b.http.transportError(err)
		}
		task, err := b.value(ctx, "GET", taskURL.String(), nil, false)
		if err == nil {
			switch valueString(task, "task_status") {
			case "SUCCESS":
				return nil
			case "FAILED":
				result, _ := valueAt(task, "merge_result").(map[string]any)
				nested, _ := result["error"].(map[string]any)
				message, present := nested["message"]
				if !present {
					message = result["message"]
				}
				reason, ok := message.(string)
				if !ok {
					reason = "Bitbucket reported the merge as failed (a conflict, a hook or a merge check)"
				}
				return core.Error{Kind: core.Conflict, Detail: "bitbucket: the merge failed: " + reason}
			}
		}
		if time.Now().Add(interval).After(deadline) {
			return bitbucketMergePending()
		}
	}
}
func (b *Bitbucket) Decline(ctx context.Context, r RemoteRef, n uint64) error {
	return b.ok(ctx, "POST", bitbucketPRPath(r, fmt.Sprintf("/%d/decline", n)), nil)
}
func (b *Bitbucket) RequestChanges(ctx context.Context, r RemoteRef, n uint64, body *string) error {
	if body != nil && strings.TrimSpace(*body) != "" {
		if _, err := b.Comment(ctx, r, n, NewPrCommentRequest{Body: strings.TrimSpace(*body)}); err != nil {
			return err
		}
	}
	return b.ok(ctx, "POST", bitbucketPRPath(r, fmt.Sprintf("/%d/request-changes", n)), nil)
}
func (b *Bitbucket) ListPRCommits(ctx context.Context, r RemoteRef, n uint64) ([]PrCommit, error) {
	rows, err := b.rows(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/commits?pagelen=100", n)), true)
	if err != nil {
		return nil, err
	}
	result := []PrCommit{}
	for _, row := range rows {
		sha := valueString(row, "hash")
		author := valueString(row, "author", "user", "display_name")
		if author == "" {
			author = valueString(row, "author", "raw")
		}
		message := strings.TrimSuffix(strings.SplitN(valueString(row, "message"), "\n", 2)[0], "\r")
		result = append(result, PrCommit{sha, limitProviderText(sha, 8), author, providerTimestamp(valueString(row, "date")), message})
	}
	return result, nil
}
func (b *Bitbucket) ListCollaborators(ctx context.Context, r RemoteRef, q string) ([]Collaborator, error) {
	members, err := b.workspaceMembers(ctx, r.Owner)
	if err != nil {
		return nil, err
	}
	needle := asciiLower(q)
	result := []Collaborator{}
	for _, member := range members {
		if needle == "" || strings.Contains(asciiLower(member.Nickname), needle) || strings.Contains(asciiLower(member.DisplayName), needle) {
			name := member.Nickname
			if name == "" {
				name = member.UUID
			}
			result = append(result, Collaborator{name, member.DisplayName})
		}
	}
	return result, nil
}
func (b *Bitbucket) VerifyToken(ctx context.Context) (TokenCheck, error) {
	resp, err := b.send(ctx, "GET", "/user", nil)
	if err != nil {
		return TokenCheck{}, err
	}
	scopes := providerScopes(resp.Header)
	value, err := b.readValue(resp)
	if err != nil {
		return TokenCheck{}, err
	}
	login := valueString(value, "username")
	if login == "" {
		login = valueString(value, "display_name")
	}
	return TokenCheck{login, scopes}, nil
}
func (b *Bitbucket) TokenExpiry(context.Context) (*chronotime.Time, error) { return nil, nil }
func (b *Bitbucket) ListRepos(ctx context.Context, namespace string, query *string) ([]RemoteRepoSummary, error) {
	path := "/repositories/" + namespace + "?pagelen=50&sort=-updated_on"
	if query != nil && *query != "" {
		path += "&q=name~%22" + percentEncode(*query) + "%22"
	}
	value, err := b.value(ctx, "GET", path, nil, false)
	if err != nil {
		return nil, err
	}
	result := []RemoteRepoSummary{}
	for _, row := range valueArray(value, "values") {
		https, ssh := "", ""
		for _, clone := range valueArray(row, "links", "clone") {
			switch valueString(clone, "name") {
			case "https":
				if https == "" {
					https = valueString(clone, "href")
				}
			case "ssh":
				if ssh == "" {
					ssh = valueString(clone, "href")
				}
			}
		}
		private := false
		if flag := valueBool(row, "is_private"); flag != nil {
			private = *flag
		}
		result = append(result, RemoteRepoSummary{valueString(row, "full_name"), valueString(row, "name"), https, ssh, valueString(row, "description"), private, valueString(row, "updated_on")})
	}
	return result, nil
}
func bitbucketChecks(rows []any) []PrCheck {
	checks := []PrCheck{}
	for _, row := range rows {
		state := "pending"
		switch valueString(row, "state") {
		case "SUCCESSFUL":
			state = "success"
		case "FAILED", "STOPPED":
			state = "failure"
		}
		name := valueString(row, "name")
		if name == "" {
			name = valueString(row, "key")
		}
		checks = append(checks, PrCheck{name, state, valueStringOption(row, "url"), valueStringOption(row, "created_on"), valueStringOption(row, "updated_on")})
	}
	return checks
}
func (b *Bitbucket) CIStatus(ctx context.Context, r RemoteRef, n uint64) CIStatus {
	rows, err := b.rows(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/statuses?pagelen=100", n)), false)
	if err != nil {
		return NoCIStatus()
	}
	return CIFromChecks(bitbucketChecks(rows))
}
func (b *Bitbucket) ListChecks(ctx context.Context, r RemoteRef, n uint64) ([]PrCheck, error) {
	rows, err := b.rows(ctx, bitbucketPRPath(r, fmt.Sprintf("/%d/statuses?pagelen=100", n)), false)
	if err != nil {
		return nil, err
	}
	return bitbucketChecks(rows), nil
}

var _ GitProvider = (*Bitbucket)(nil)
var _ PRReviewerEditor = (*Bitbucket)(nil)
var _ PRCommentEditor = (*Bitbucket)(nil)
var _ PRReviewInboxLister = (*Bitbucket)(nil)
var _ PRReviewWithdrawer = (*Bitbucket)(nil)
var _ PRCommentReactor = (*Bitbucket)(nil)

func (b *Bitbucket) SetCommentReaction(context.Context, RemoteRef, uint64, string, string, bool) ([]PrReaction, error) {
	return nil, core.Error{Kind: core.Conflict, Detail: "comment reactions are not supported on Bitbucket Cloud"}
}
