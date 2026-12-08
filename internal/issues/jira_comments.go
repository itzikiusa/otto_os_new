package issues

import (
	"context"
	"fmt"
	"net/url"
	"otto/internal/core"
	"sort"
	"strconv"
)

func newestFirstPageSince(page []any, since string) ([]any, bool) {
	descending := true
	for i := 1; i < len(page); i++ {
		if CmpCreated(issueStringAt(page[i-1], "created"), issueStringAt(page[i], "created")) < 0 {
			descending = false
			break
		}
	}
	reached := false
	kept := []any{}
	for _, c := range page {
		if CmpCreated(issueStringAt(c, "created"), since) >= 0 {
			kept = append(kept, c)
		} else {
			reached = true
		}
	}
	return kept, reached && descending
}
func (c *JiraClient) ListComments(ctx context.Context, key string) ([]IssueComment, error) {
	return c.walkComments(ctx, key, nil)
}
func (c *JiraClient) ListCommentsSince(ctx context.Context, key, since string) ([]IssueComment, error) {
	return c.walkComments(ctx, key, &since)
}
func (c *JiraClient) walkComments(ctx context.Context, key string, since *string) ([]IssueComment, error) {
	order := "created"
	if since != nil {
		order = "-created"
	}
	all := []any{}
	var start uint64
	complete := false
	for pageNo := 0; pageNo < 20; pageNo++ {
		body, e := c.getJSON(ctx, c.t.base+"/rest/api/3/issue/"+pathSeg(key)+"/comment", url.Values{"orderBy": {order}, "startAt": {strconv.FormatUint(start, 10)}, "maxResults": {"100"}}, "jira list_comments "+key, "jira list_comments")
		if e != nil {
			return nil, e
		}
		page := issueArrayAt(body, "comments")
		got := uint64(len(page))
		total, _ := adfUint(issueValueAt(body, "total"))
		start += got
		reached := false
		if since != nil {
			var kept []any
			kept, reached = newestFirstPageSince(page, *since)
			all = append(all, kept...)
		} else {
			all = append(all, page...)
		}
		if reached || start >= total {
			complete = true
			break
		}
		if got == 0 {
			break
		}
	}
	if !complete {
		return nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("jira comments for %s are incomplete after %d rows; backlog exceeds the page limit or the upstream page was empty; cursor has not advanced", key, start)}
	}
	if since != nil {
		sort.SliceStable(all, func(i, j int) bool {
			return CmpCreated(issueStringAt(all[i], "created"), issueStringAt(all[j], "created")) < 0
		})
	}
	out := []IssueComment{}
	for _, v := range all {
		md := ""
		if body := issueValueAt(v, "body"); body != nil {
			md = ADFToMarkdown(body)
		}
		out = append(out, IssueComment{ID: issueStringAt(v, "id"), Author: issueStringAt(v, "author", "displayName"), Created: issueStringAt(v, "created"), BodyMD: md})
	}
	return out, nil
}
