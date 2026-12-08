package issues

import (
	"context"
	"errors"
	"net"
	"otto/internal/core"
	"strings"
	"testing"
)

func TestSourceConfluenceEveryCallRefusesCleartextSite(t *testing.T) {
	ctx := context.Background()
	for _, base := range []string{"http://192.0.2.1", "http://192.0.2.1/wiki/", "ws://192.0.2.1"} {
		c := NewConfluenceClient(base, "me@example.com", "secret-token")
		refused := func(what string, e error) {
			t.Helper()
			var ce core.Error
			if !errors.As(e, &ce) || ce.Kind != core.Invalid || !strings.Contains(ce.Detail, "confluence base url") {
				t.Fatalf("%s:%v", what, e)
			}
		}
		_, e := c.GetPage(ctx, "1")
		refused("get_page", e)
		_, e = c.CreatePage(ctx, "S", "T", "<p/>", nil)
		refused("create_page", e)
		_, e = c.UpdatePage(ctx, "1", "T", "<p/>", 3)
		refused("update_page", e)
		_, e = c.AddComment(ctx, "1", "<p/>")
		refused("add_comment", e)
		_, e = c.ListSpaces(ctx)
		refused("list_spaces", e)
		_, _, e = c.ListSpacesPaged(ctx)
		refused("list_spaces_paged", e)
		space := "S"
		_, e = c.SearchPages(ctx, &space, "q")
		refused("search_pages", e)
		_, e = c.SearchCQL(ctx, "type=page", nil, 0, 25)
		refused("search_cql", e)
		_, e = c.ListComments(ctx, "1")
		refused("list_comments", e)
		_, e = c.ListCommentsSince(ctx, "1", "2026-01-01T00:00:00.000Z")
		refused("list_comments_since", e)
		exp := PageExpect{Title: "T", SpaceKey: &space, Version: 1, Storage: "<p/>"}
		for _, v := range []IssueVerification{c.VerifyPage(ctx, "1", exp), c.VerifyComment(ctx, "2", "1", "<p/>")} {
			found := false
			for _, check := range v.Checks {
				found = found || check.Name == "read_back" && strings.Contains(check.Detail, "confluence base url")
			}
			if v.OK || !found {
				t.Fatal(v)
			}
		}
	}
}
func TestSourceConfluenceLoopbackPlainHTTPMayPass(t *testing.T) {
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	origin := "http://" + listener.Addr().String()
	listener.Close()
	_, e = NewConfluenceClient(origin, "me@example.com", "t").GetPage(context.Background(), "1")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Upstream {
		t.Fatal(e)
	}
}
