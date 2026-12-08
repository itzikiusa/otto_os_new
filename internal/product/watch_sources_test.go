package product

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestActualCommentClientsFilterSeenTiesAndSortInstants(t *testing.T) {
	for _, kind := range []string{"jira", "confluence"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
					t.Error("missing synthetic authorization")
				}
				rows := []any{}
				for _, v := range [][2]string{{"newer", "2026-10-25T02:20:01.000+0200"}, {"seen", "2026-10-25T02:20:00.000+0200"}, {"tie", "2026-10-25T02:20:00.000+0200"}, {"old", "2026-10-25T02:50:00.000+0300"}} {
					if kind == "jira" {
						rows = append(rows, map[string]any{"id": v[0], "created": v[1], "author": map[string]any{"displayName": "PO"}, "body": map[string]any{"type": "doc", "version": 1, "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "answer"}}}}}})
					} else {
						rows = append(rows, map[string]any{"id": v[0], "history": map[string]any{"createdDate": v[1], "createdBy": map[string]any{"displayName": "PO"}}, "body": map[string]any{"storage": map[string]any{"value": "<p>answer</p>"}}})
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if kind == "jira" {
					if r.URL.Path != "/rest/api/3/issue/KEY/comment" {
						t.Error(r.URL.Path)
					}
					json.NewEncoder(w).Encode(map[string]any{"comments": rows, "total": 4})
				} else {
					if r.URL.Path != "/wiki/rest/api/content/KEY/child/comment" {
						t.Error(r.URL.Path)
					}
					json.NewEncoder(w).Encode(map[string]any{"results": rows})
				}
			}))
			defer server.Close()
			_, svc := serviceFixture(t)
			ctx := context.Background()
			account, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Account", BaseURL: server.URL, TokenRef: "token"})
			if e != nil {
				t.Fatal(e)
			}
			if e = svc.secrets.Put("token", "tok"); e != nil {
				t.Fatal(e)
			}
			story := productrepo.ProductStory{SourceKind: kind, SourceKey: "KEY"}
			rows, e := svc.ListNewComments(ctx, story, account, ptr("2026-10-25T02:20:00.000+0200|seen"))
			if e != nil || len(rows) != 2 || rows[0].ID != "tie" || rows[1].ID != "newer" || rows[0].Author != "PO" || !strings.Contains(rows[0].BodyMD, "answer") {
				t.Fatal(rows, e)
			}
			all, e := svc.ListNewComments(ctx, story, account, nil)
			if e != nil || len(all) != 4 || all[0].ID != "old" {
				t.Fatal(all, e)
			}
		})
	}
}
