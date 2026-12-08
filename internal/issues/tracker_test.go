package issues

import (
	"context"
	"errors"
	"otto/internal/core"
	"strings"
	"testing"
)

func trackerAccount(provider IssueProviderKind) IssueAccount {
	return IssueAccount{ID: "a1", UserID: "u1", Provider: provider, Label: "Work", Email: "me@example.com", TokenRef: "ref", BaseURL: "https://example.atlassian.net"}
}
func TestSourceTrackerProvider(t *testing.T) {
	j := NewTrackerForAccount(trackerAccount(Jira), "fixture")
	if j.Provider() != Jira || j.AsJira() == nil {
		t.Fatal(j)
	}
	l := NewTrackerForAccount(trackerAccount(Linear), "lin_api_fixture")
	if l.Provider() != Linear || l.AsJira() != nil {
		t.Fatal(l)
	}
}
func TestSourceTrackerWrongRawLanguage(t *testing.T) {
	ctx := context.Background()
	l := NewTrackerForAccount(trackerAccount(Linear), "lin_api_fixture")
	j := NewTrackerForAccount(trackerAccount(Jira), "fixture")
	for _, c := range []struct {
		client *Tracker
		query  RawQuery
		part   string
	}{{l, RawQuery{Kind: QueryJQL, Text: "project = X"}, "Linear account"}, {j, RawQuery{Kind: QueryLinearFilter, Text: "{}"}, "Jira account"}, {l, RawQuery{Kind: QueryNative, Text: "project = X"}, "IssueFilter"}} {
		_, e := c.client.SearchRaw(ctx, c.query, 0, 25)
		var ce core.Error
		if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, c.part) {
			t.Fatal(e)
		}
	}
}
func TestSourceTrackerJiraOnly(t *testing.T) {
	l := NewTrackerForAccount(trackerAccount(Linear), "lin_api_fixture")
	_, _, e := l.AttachmentBytes(context.Background(), "1")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, "Linear") {
		t.Fatal(e)
	}
	fields, e := l.Editmeta(context.Background(), "ENG-1")
	if e != nil || len(fields) != 0 {
		t.Fatal(fields, e)
	}
	if RequireConfluence(trackerAccount(Jira)) != nil {
		t.Fatal("jira refused")
	}
	if _, e := ConfluenceForAccount(trackerAccount(Linear), "lin_api_fixture"); e == nil {
		t.Fatal("linear accepted")
	}
	if _, e := ConfluenceForAccount(trackerAccount(Jira), "fixture"); e != nil {
		t.Fatal(e)
	}
	e = RequireConfluence(trackerAccount(Linear))
	if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, "Linear account") {
		t.Fatal(e)
	}
}
