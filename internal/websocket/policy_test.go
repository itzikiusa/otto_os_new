package websocket

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
)

func TestScopeTableCoversEverySourceFixture(t *testing.T) {
	raw, e := os.ReadFile("../events/testdata/source-events.json")
	if e != nil {
		t.Fatal(e)
	}
	var variants []struct {
		Tag      string            `json:"tag"`
		Fixtures []json.RawMessage `json:"fixtures"`
	}
	if e = json.Unmarshal(raw, &variants); e != nil {
		t.Fatal(e)
	}
	if len(variants) != 80 {
		t.Fatalf("source inventory changed: %d", len(variants))
	}
	for _, v := range variants {
		t.Run(v.Tag, func(t *testing.T) {
			for _, raw := range v.Fixtures {
				event, e := events.DecodeEvent(raw)
				if e != nil {
					t.Fatal(e)
				}
				if _, ok := scopeOf(event.Clone()); !ok {
					t.Fatal("unclassified source variant")
				}
			}
		})
	}
}
func TestAuthorizationCachesSourceTTLBoundsAndRemoval(t *testing.T) {
	now := time.Now()
	cache := newAuthCaches(now)
	person := identity.User{ID: "person"}
	owner := "person"
	owners := &fakeOwners{owner: &owner}
	roles := &fakeRoles{allowed: map[auth.Role]bool{auth.Viewer: true}, calls: map[auth.Role]int{}}
	cfg := EventsConfig{Roles: roles, Owners: owners}
	event := events.SessionRemoved{SessionID: "s", WorkspaceID: "w"}
	if !allowed(context.Background(), cfg, person, event, cache) || !allowed(context.Background(), cfg, person, event, cache) || owners.calls != 1 || roles.calls[auth.Viewer] != 1 {
		t.Fatal("cache miss", owners.calls, roles.calls)
	}
	cache.forget(event)
	if !allowed(context.Background(), cfg, person, event, cache) || owners.calls != 2 {
		t.Fatal("removed owner retained")
	}
	roles.allowed[auth.Viewer] = false
	cache.expire(now.Add(60*time.Second - time.Nanosecond))
	if !allowed(context.Background(), cfg, person, event, cache) {
		t.Fatal("role expired early")
	}
	cache.expire(now.Add(60 * time.Second))
	if allowed(context.Background(), cfg, person, event, cache) {
		t.Fatal("role retained at TTL")
	}
	for i := 0; i < 4096; i++ {
		cache.owner[string(rune(i))] = &owner
	}
	cache.expire(now.Add(60 * time.Second))
	if len(cache.owner) != 0 {
		t.Fatal("owner capacity unbounded")
	}
}
func TestSessionUnknownOwnerRootOnlyAfterViewer(t *testing.T) {
	roles := &fakeRoles{allowed: map[auth.Role]bool{auth.Viewer: true, auth.Admin: true}, calls: map[auth.Role]int{}}
	cfg := EventsConfig{Roles: roles, Owners: &fakeOwners{}}
	event := events.SessionRemoved{SessionID: "s", WorkspaceID: "w"}
	if allowed(context.Background(), cfg, identity.User{ID: "admin"}, event, newAuthCaches(time.Now())) {
		t.Fatal("unknown owner admitted admin")
	}
	if !allowed(context.Background(), cfg, identity.User{ID: "root", IsRoot: true}, event, newAuthCaches(time.Now())) {
		t.Fatal("unknown owner denied root with viewer")
	}
	roles.allowed[auth.Viewer] = false
	if allowed(context.Background(), cfg, identity.User{ID: "root", IsRoot: true}, event, newAuthCaches(time.Now())) {
		t.Fatal("root bypassed source role checker")
	}
}

// serde_json 1.0.151 read.rs parse_unicode_escape requires paired surrogates
// for String fields; Go encoding/json otherwise silently substitutes U+FFFD.
func TestSubscribeSourceUnicodeEscapes(t *testing.T) {
	for _, raw := range []string{`{"type":"subscribe","topics":["\ud800"]}`, `{"type":"subscribe","topics":["\udc01"]}`, `{"type":"subscribe","topics":["\ud83c\uffff"]}`} {
		if _, ok := parseSubscribe(raw); ok {
			t.Fatalf("accepted malformed source String %s", raw)
		}
	}
	for _, raw := range []string{`{"type":"subscribe","topics":["\ud83c\udf0d"]}`, `{"type":"subscribe","topics":["�"]}`, `{"type":"subscribe","topics":["\\ud800"]}`, `{"ignored":"\ud800","type":"subscribe","topics":[]}`} {
		if _, ok := parseSubscribe(raw); !ok {
			t.Fatalf("rejected source String %s", raw)
		}
	}
}

// Plain derived structs expose Serde's positional sequence representation.
// Rejecting this accepted source form would tighten legacy client behavior.
func TestSubscribeSourceSequenceRepresentation(t *testing.T) {
	filter, ok := parseSubscribe(`["subscribe",["notice","future"]]`)
	if !ok || !filter["notice"] || !filter["future"] {
		t.Fatal(filter, ok)
	}
	filter, ok = parseSubscribe(`["subscribe",[]]`)
	if !ok || filter != nil {
		t.Fatal(filter, ok)
	}
	for _, raw := range []string{`["subscribe"]`, `["subscribe",null]`, `["subscribe",[],1]`} {
		if _, ok := parseSubscribe(raw); ok {
			t.Fatal(raw)
		}
	}
}

// Serde IgnoredAny uses an iterative stack and no Value recursion bound. Go's
// generic decoder instead imposes 10000 levels even on RawMessage skips.
func TestSubscribeSourceDeepIgnoredField(t *testing.T) {
	raw := `{"future":` + strings.Repeat("[", 12000) + `0` + strings.Repeat("]", 12000) + `,"type":"subscribe","topics":[]}`
	if len(raw) > MaxClientFrame {
		t.Fatal("fixture exceeds actual client-frame limit")
	}
	filter, ok := parseSubscribe(raw)
	if !ok || filter != nil {
		t.Fatal("source-compatible ignored field was depth-limited")
	}
}
