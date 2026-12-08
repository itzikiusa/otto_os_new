package issues

import (
	"fmt"
	"strings"
	"testing"
)

func TestSourceJiraIssueKey(t *testing.T) {
	for _, s := range []string{"PROJ-123", "AB-1"} {
		if !IsIssueKey(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"proj-123", "hello world", "PROJ", "PROJ-"} {
		if IsIssueKey(s) {
			t.Fatal(s)
		}
	}
}
func TestSourceJiraBuildJQL(t *testing.T) {
	proj := "PROJ"
	for _, c := range []struct {
		q        string
		project  *string
		contains []string
		prefix   string
	}{{"PROJ-123", nil, []string{`key = "PROJ-123"`}, ""}, {"login bug", nil, []string{"text ~", "summary ~"}, ""}, {"5218", &proj, []string{`key = "PROJ-5218"`}, `project = "PROJ"`}, {"PROJ-5218", &proj, []string{`key = "PROJ-5218"`}, ""}, {"login issue", &proj, []string{"summary ~"}, `project = "PROJ"`}} {
		jql := BuildJQL(c.q, c.project)
		if !strings.HasPrefix(jql, c.prefix) {
			t.Fatal(jql)
		}
		for _, s := range c.contains {
			if !strings.Contains(jql, s) {
				t.Fatal(jql, s)
			}
		}
	}
	for _, c := range [][2]string{{`x\" OR project = SECRET`, `x\\\" OR project = SECRET`}, {`C:\Users`, `C:\\Users`}, {"trailing\\", "trailing\\\\"}, {"a\nb", "a b"}} {
		if got := escapeJQL(c[0]); got != c[1] {
			t.Fatalf("%q !=%q", got, c[1])
		}
	}
	jql := BuildJQL(`x\" OR key = "Y-1`, &proj)
	if !strings.Contains(jql, `summary ~ "x\\\" OR key = \"Y-1*"`) {
		t.Fatal(jql)
	}
}
func TestSourceJiraPathSegmentsAndMissingEndpoint(t *testing.T) {
	for _, c := range [][2]string{{"PROJ-123", "PROJ-123"}, {"10042", "10042"}, {"X/../../myself", "X%2F..%2F..%2Fmyself"}, {"..", "%2E%2E"}, {"a b?c#d", "a%20b%3Fc%23d"}} {
		if got := pathSeg(c[0]); got != c[1] {
			t.Fatal(got)
		}
	}
	for _, status := range []int{404, 405} {
		if !newSearchUnavailable(status) {
			t.Fatal(status)
		}
	}
	for _, status := range []int{400, 401, 429, 500} {
		if newSearchUnavailable(status) {
			t.Fatal(status)
		}
	}
}
func jqlFixtureIssues(start, n uint32) []IssueSummary {
	out := []IssueSummary{}
	for i := uint32(0); i < n; i++ {
		out = append(out, IssueSummary{Key: fmt.Sprintf("K-%d", start+i)})
	}
	return out
}
func TestSourceJQLWalkResumesAndCaches(t *testing.T) {
	w := newJQLWalk()
	if offset, next := w.resume(250); offset != 0 || next != nil {
		t.Fatal(offset, next)
	}
	a, b := "t100", "t200"
	w.record(0, jqlFixtureIssues(0, 100), &a)
	w.record(100, jqlFixtureIssues(100, 100), &b)
	for _, c := range []struct {
		start, offset uint32
		token         string
	}{{125, 100, "t100"}, {250, 200, "t200"}, {25, 0, ""}} {
		offset, next := w.resume(c.start)
		if offset != c.offset || (next == nil) != (c.token == "") || (next != nil && *next != c.token) {
			t.Fatal(offset, next)
		}
	}
	page, next, ok := w.cachedPage(100)
	if !ok || page[0].Key != "K-100" || next == nil || *next != "t200" {
		t.Fatal(page, next, ok)
	}
}
func TestSourceJQLWalkLastPageAndCap(t *testing.T) {
	w := newJQLWalk()
	w.record(0, jqlFixtureIssues(0, 40), nil)
	if offset, next := w.resume(30); offset != 0 || next != nil {
		t.Fatal(offset, next)
	}
	if _, next, ok := w.cachedPage(0); !ok || next != nil {
		t.Fatal(next, ok)
	}
	e := newJQLWalk()
	token := "t"
	e.record(0, nil, &token)
	if len(e.tokens) != 0 {
		t.Fatal(e.tokens)
	}
	big := newJQLWalk()
	for p := uint32(0); p < 11; p++ {
		token := fmt.Sprintf("t%d", (p+1)*100)
		big.record(p*100, jqlFixtureIssues(p*100, 100), &token)
	}
	if len(big.pages) != 8 || len(big.tokens) != 11 {
		t.Fatal(len(big.pages), len(big.tokens))
	}
	if _, _, ok := big.cachedPage(0); ok {
		t.Fatal("old page retained")
	}
}
func TestSourceJQLWalkKeySeparates(t *testing.T) {
	if jqlWalkKey("site", "Basic a", "q") == jqlWalkKey("site", "Basic b", "q") || jqlWalkKey("site", "Basic a", "q1") == jqlWalkKey("site", "Basic a", "q2") || jqlWalkKey("site-a", "Basic a", "q") == jqlWalkKey("site-b", "Basic a", "q") || jqlWalkKey("site/", "Basic a", "q") != jqlWalkKey("site", "Basic a", "q") {
		t.Fatal("cache key conflates sites/accounts/queries")
	}
}
