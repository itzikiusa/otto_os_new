package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strconv"
	"strings"
	"testing"
)

func commentFixture(id, created string) any { return map[string]any{"id": id, "created": created} }
func TestSourceJiraNewestFirstPageCursorAndTies(t *testing.T) {
	page := []any{}
	for _, d := range []int{5, 4, 3, 2} {
		page = append(page, commentFixture(strconv.Itoa(d), fmt.Sprintf("2026-01-%02dT00:00:00.000+0000", d)))
	}
	got, reached := newestFirstPageSince(page, "2026-01-04T00:00:00.000+0000")
	if len(got) != 2 || issueStringAt(got[0], "id") != "5" || issueStringAt(got[1], "id") != "4" || !reached {
		t.Fatal(got, reached)
	}
}
func TestSourceJiraCommentsDSTByInstant(t *testing.T) {
	cursor := "2026-10-25T02:50:00.000+0300"
	got, reached := newestFirstPageSince([]any{commentFixture("new", "2026-10-25T02:20:00.000+0200"), commentFixture("seen", "2026-10-25T02:50:00.000+0300"), commentFixture("old", "2026-10-25T01:00:00.000+0300")}, cursor)
	if len(got) != 2 || issueStringAt(got[0], "id") != "new" || issueStringAt(got[1], "id") != "seen" || !reached {
		t.Fatal(got, reached)
	}
	if CmpCreated("2026-10-25T00:00:00.000+0000", "2026-10-25T03:00:00.000+0300") != 0 || CmpCreated("2026-10-25T00:00:00Z", "2026-10-25T00:00:01.5+00:00") >= 0 || CmpCreated("", "2026-01-01T00:00:00Z") >= 0 {
		t.Fatal("timestamp comparison")
	}
}
func TestSourceJiraNewestPageWithoutOlderKeepsWalking(t *testing.T) {
	got, reached := newestFirstPageSince([]any{commentFixture("9", "2026-02-09T00:00:00.000+0000"), commentFixture("8", "2026-02-08T00:00:00.000+0000")}, "2026-01-01T00:00:00.000+0000")
	if len(got) != 2 || reached {
		t.Fatal(got, reached)
	}
}
func TestSourceJiraAscendingPageNeverStopsEarly(t *testing.T) {
	got, reached := newestFirstPageSince([]any{commentFixture("1", "2026-01-01T00:00:00.000+0000"), commentFixture("2", "2026-03-01T00:00:00.000+0000")}, "2026-02-01T00:00:00.000+0000")
	if len(got) != 1 || issueStringAt(got[0], "id") != "2" || reached {
		t.Fatal(got, reached)
	}
}
func TestSourceJiraCommentBacklogOverCapIsError(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("startAt"))
		comments := []any{}
		for i := offset; i < min(offset+100, 2001); i++ {
			comments = append(comments, map[string]any{"id": strconv.Itoa(i), "created": "2026-10-18T10:00:00Z", "body": nil})
		}
		json.NewEncoder(w).Encode(map[string]any{"comments": comments, "total": 2001})
	}))
	defer s.Close()
	_, e := NewJiraClient(s.URL, "e", "t").ListCommentsSince(context.Background(), "P-1", "2026-10-17T10:00:00Z")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Upstream || !strings.Contains(ce.Detail, "incomplete") {
		t.Fatal(e)
	}
}
