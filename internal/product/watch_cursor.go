package product

import (
	"context"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"sort"
	"strconv"
	"strings"
)

type CommentInfo struct{ ID, Author, BodyMD, Created string }

func parseWatchCursor(cursor string) (string, map[string]bool) {
	timestamp, ids, ok := strings.Cut(cursor, "|")
	seen := map[string]bool{}
	if ok {
		for _, id := range strings.Split(ids, ",") {
			if id != "" {
				seen[id] = true
			}
		}
	}
	return timestamp, seen
}
func BuildWatchCursor(comments []CommentInfo) *string {
	if len(comments) == 0 {
		return nil
	}
	newest := comments[0].Created
	for _, c := range comments[1:] {
		if issues.CmpCreated(c.Created, newest) >= 0 {
			newest = c.Created
		}
	}
	ids := []string{}
	for _, c := range comments {
		if issues.CmpCreated(c.Created, newest) == 0 {
			ids = append(ids, c.ID)
		}
	}
	cursor := newest + "|" + strings.Join(ids, ",")
	return &cursor
}
func AdvanceWatchCursor(previous *string, comments []CommentInfo) *string {
	batch := BuildWatchCursor(comments)
	if batch == nil {
		return nil
	}
	timestamp, ids := parseWatchCursor(*batch)
	if previous != nil {
		old, oldIDs := parseWatchCursor(*previous)
		cmp := issues.CmpCreated(timestamp, old)
		if cmp < 0 {
			v := *previous
			return &v
		}
		if cmp == 0 {
			for id := range oldIDs {
				ids[id] = true
			}
		}
	}
	ordered := []string{}
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	cursor := timestamp + "|" + strings.Join(ordered, ",")
	return &cursor
}
func buildQuestionsComment(questions []productrepo.ProductQuestion) string {
	var out strings.Builder
	out.WriteString("Clarifying questions from Otto:\n\n")
	for i, q := range questions {
		out.WriteString(strconv.Itoa(i + 1))
		out.WriteString(". ")
		out.WriteString(q.Text)
		out.WriteByte('\n')
	}
	return out.String()
}
func (s *Service) ListNewComments(ctx context.Context, story productrepo.ProductStory, account issues.IssueAccount, since *string) ([]CommentInfo, error) {
	token, e := s.accountToken(account)
	if e != nil {
		return nil, e
	}
	var sinceTS *string
	if since != nil {
		ts, _ := parseWatchCursor(*since)
		sinceTS = &ts
	}
	comments := []CommentInfo{}
	switch story.SourceKind {
	case "jira":
		client := issues.NewTrackerForAccount(account, token)
		var rows []issues.IssueComment
		if sinceTS != nil {
			rows, e = client.ListCommentsSince(ctx, story.SourceKey, *sinceTS)
		} else {
			rows, e = client.ListComments(ctx, story.SourceKey)
		}
		if e != nil {
			return nil, e
		}
		for _, c := range rows {
			comments = append(comments, CommentInfo{ID: c.ID, Author: c.Author, BodyMD: c.BodyMD, Created: c.Created})
		}
	case "confluence":
		client, err := issues.ConfluenceForAccount(account, token)
		if err != nil {
			return nil, err
		}
		var rows []issues.PageComment
		if sinceTS != nil {
			rows, e = client.ListCommentsSince(ctx, story.SourceKey, *sinceTS)
		} else {
			rows, e = client.ListComments(ctx, story.SourceKey)
		}
		if e != nil {
			return nil, e
		}
		for _, c := range rows {
			comments = append(comments, CommentInfo{ID: c.ID, Author: c.Author, BodyMD: c.BodyMD, Created: c.Created})
		}
	default:
		return nil, invalid("list_new_comments: unsupported source_kind: " + story.SourceKind)
	}
	if since != nil {
		timestamp, seen := parseWatchCursor(*since)
		kept := comments[:0]
		for _, c := range comments {
			cmp := issues.CmpCreated(c.Created, timestamp)
			if cmp > 0 || cmp == 0 && !seen[c.ID] {
				kept = append(kept, c)
			}
		}
		comments = kept
	}
	sort.SliceStable(comments, func(i, j int) bool { return issues.CmpCreated(comments[i].Created, comments[j].Created) < 0 })
	return comments, nil
}
