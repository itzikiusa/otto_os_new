package channels

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/orderedjson"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSlackDirectorySourceParsing(t *testing.T) {
	v, e := orderedjson.Decode([]byte(`{"members":[{"id":"U1","name":"dana","profile":{"display_name":"Dana","real_name":"Dana Levi"}},{"id":"U2","name":"avi","profile":{"display_name":"","real_name":"Avi Cohen"}},{"id":"U3","name":"ghost","deleted":true,"profile":{"real_name":"Gone"}},{"id":"B1","name":"zendesk","is_bot":true,"profile":{}},{"id":"USLACKBOT","name":"slackbot"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	u := parseDirectoryUsers(v)
	if len(u) != 3 || u[0].ID != "U1" || u[0].Name != "Dana" || u[1].ID != "U2" || u[1].Name != "Avi Cohen" || u[2].Name != "zendesk" || !u[2].IsBot || u[0].IsBot || u[0].Handle != "dana" {
		t.Fatal(u)
	}
	v, _ = orderedjson.Decode([]byte(`{"channels":[{"id":"C1","name":"general","is_private":false},{"id":"G1","name":"ops","is_private":true},{"name":"no-id"}]}`))
	c := parseDirectoryChannels(v)
	if len(c) != 2 || !c[1].IsPrivate || c[0].Name != "general" {
		t.Fatal(c)
	}
	if !strings.Contains(directoryExplain("slack users.list: missing_scope", "users:read"), "`users:read`") {
		t.Fatal("scope")
	}
	s := "slack users.list: ratelimited (retry after 3s)"
	if directoryExplain(s, "users:read") != s {
		t.Fatal("error changed")
	}
}
func TestSlackDirectoryActualPaginationFallbackCacheAndRefresh(t *testing.T) {
	var users, channels atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Query().Get("limit") != "200" {
			t.Error(r.Header, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/users.list":
			users.Add(1)
			if r.URL.Query().Get("cursor") == "" {
				w.Write([]byte(`{"ok":true,"members":[{"id":"U1","name":"one"}],"response_metadata":{"next_cursor":"next+page"}}`))
			} else {
				if r.URL.Query().Get("cursor") != "next+page" {
					t.Error(r.URL)
				}
				w.Write([]byte(`{"ok":true,"members":[{"id":"U2","name":"two"}]}`))
			}
		case "/conversations.list":
			channels.Add(1)
			if r.URL.Query().Get("types") == "public_channel,private_channel" {
				w.Write([]byte(`{"ok":false,"error":"missing_scope"}`))
			} else {
				if r.URL.Query().Get("types") != "public_channel" || r.URL.Query().Get("exclude_archived") != "true" {
					t.Error(r.URL)
				}
				w.Write([]byte(`{"ok":true,"channels":[{"id":"C1","name":"general"}]}`))
			}
		default:
			t.Error(r.URL)
		}
	}))
	defer server.Close()
	client := NewSlackDirectoryClient(SlackDirectoryOptions{Base: server.URL, HTTP: server.Client()})
	d := client.Lookup(context.Background(), "fixture", false)
	if len(d.Users) != 2 || len(d.Channels) != 1 || d.UsersError != nil || d.ChannelsError != nil || d.Truncated {
		t.Fatal(d)
	}
	d.Users[0].Name = "mutated"
	if next := client.Lookup(context.Background(), "fixture", false); next.Users[0].Name != "one" || users.Load() != 2 || channels.Load() != 2 {
		t.Fatal(next, users.Load(), channels.Load())
	}
	client.Lookup(context.Background(), "fixture", true)
	if users.Load() != 4 || channels.Load() != 4 {
		t.Fatal("refresh", users.Load(), channels.Load())
	}
}
func TestSlackDirectoryActualCapAndFailedPartsAreNotCached(t *testing.T) {
	var n atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.URL.Path == "/users.list" {
			w.Write([]byte(`{"ok":true,"members":[{"id":"U"}],"response_metadata":{"next_cursor":"more"}}`))
		} else {
			w.Write([]byte(`{"ok":false,"error":"missing_scope"}`))
		}
	}))
	defer s.Close()
	c := NewSlackDirectoryClient(SlackDirectoryOptions{Base: s.URL, HTTP: s.Client()})
	for range 2 {
		d := c.Lookup(context.Background(), "fixture", false)
		if !d.Truncated || len(d.Users) != 10 || d.ChannelsError == nil || !strings.Contains(*d.ChannelsError, "`channels:read`") {
			t.Fatal(d)
		}
	}
	if n.Load() != 24 {
		t.Fatal(n.Load())
	}
}
