package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/identity"
	"testing"
	"time"
)

func fakeContext(id string) Context {
	u := identity.User{ID: id, Username: id}
	return Context{RealUser: u, EffectiveUser: u}
}
func TestCacheHitMissExpiryAndReverseBound(t *testing.T) {
	c := NewCache(true)
	defer c.Close()
	if c.Get("missing") != nil {
		t.Fatal("hit")
	}
	for i := 0; i < 100; i++ {
		c.InsertIfCurrent(c.Generation(), "h", "u", fakeContext("u"))
		c.mu.Lock()
		v := c.entries["h"]
		v.at = time.Now().Add(-11 * time.Second)
		c.entries["h"] = v
		c.mu.Unlock()
		if c.Get("h") != nil {
			t.Fatal("expired")
		}
	}
	if len(c.entries) != 0 || len(c.byUser) != 0 {
		t.Fatal("reverse leak")
	}
	c.InsertIfCurrent(c.Generation(), "h", "u", fakeContext("u"))
	c.InvalidateUser("u")
	if c.Get("h") != nil {
		t.Fatal("invalidation")
	}
	off := NewCache(false)
	defer off.Close()
	off.InsertIfCurrent(0, "h", "u", fakeContext("u"))
	if off.Get("h") != nil {
		t.Fatal("disabled")
	}
}
func TestCacheCapacityAndProcessInvalidation(t *testing.T) {
	a := NewCache(true)
	defer a.Close()
	b := NewCache(true)
	defer b.Close()
	for i := 0; i < 4130; i++ {
		a.InsertIfCurrent(a.Generation(), fmt.Sprint(i), "u", fakeContext("u"))
	}
	if len(a.entries) > 4096 || a.Get("4129") == nil {
		t.Fatal("capacity")
	}
	for _, c := range []*Cache{a, b} {
		c.InsertIfCurrent(c.Generation(), "one", "u", fakeContext("u"))
		c.InsertIfCurrent(c.Generation(), "two", "v", fakeContext("v"))
	}
	EvictEverywhere("one")
	EvictUserEverywhere("v")
	for _, c := range []*Cache{a, b} {
		if c.Get("one") != nil || c.Get("two") != nil {
			t.Fatal("process invalidation")
		}
	}
}
func TestCachePendingFillHistory(t *testing.T) {
	c := NewCache(true)
	defer c.Close()
	started := c.Generation()
	c.Evict("other")
	c.EvictUser("other")
	c.InsertIfCurrent(started, "valid", "u", fakeContext("u"))
	if c.Get("valid") == nil {
		t.Fatal("unrelated revocation")
	}
	started = c.Generation()
	c.Evict("revoked")
	c.InsertIfCurrent(started, "revoked", "u", fakeContext("u"))
	if c.Get("revoked") != nil {
		t.Fatal("stale fill")
	}
	started = c.Generation()
	c.EvictUser("u")
	c.InsertIfCurrent(started, "newhash", "u", fakeContext("u"))
	if c.Get("newhash") != nil {
		t.Fatal("stale user fill")
	}
	started = c.Generation()
	for i := 0; i < 129; i++ {
		c.Evict(fmt.Sprint(i))
	}
	c.InsertIfCurrent(started, "ancient", "ancient", fakeContext("ancient"))
	if c.Get("ancient") != nil {
		t.Fatal("history cutoff")
	}
}
func TestCacheClonesScopeValues(t *testing.T) {
	c := NewCache(true)
	defer c.Close()
	v := fakeContext("u")
	v.MCPScope = &MCPScope{Tools: ptr([]string{"read"})}
	c.InsertIfCurrent(c.Generation(), "h", "u", v)
	(*v.MCPScope.Tools)[0] = "write"
	got := c.Get("h")
	if (*got.MCPScope.Tools)[0] != "read" {
		t.Fatal("insert aliased")
	}
	(*got.MCPScope.Tools)[0] = "other"
	if (*c.Get("h").MCPScope.Tools)[0] != "read" {
		t.Fatal("get aliased")
	}
}
func TestScopeJSONAndCredentialSemantics(t *testing.T) {
	var s MCPScope
	if e := json.Unmarshal([]byte(`{}`), &s); e != nil || s.AllowWrites || s.Tools != nil || s.WorkspaceID != nil {
		t.Fatal(s, e)
	}
	s.Tools = ptr([]string{})
	b, e := json.Marshal(s)
	if e != nil || string(b) != `{"tools":[],"allow_writes":false,"workspace_id":null}` {
		t.Fatal(string(b), e)
	}
	if s.DenyReason("read", false, nil) == nil {
		t.Fatal("empty list allowed")
	}
	s = UnrestrictedMCPScope()
	if s.DenyReason("write", true, ptr("ws")) != nil {
		t.Fatal("unrestricted")
	}
	s.AllowWrites = false
	if s.DenyReason("write", true, nil) == nil {
		t.Fatal("readonly")
	}
	s.WorkspaceID = ptr("pin")
	if s.DenyReason("read", false, ptr("other")) == nil || s.DenyReason("read", false, nil) != nil {
		t.Fatal("pin")
	}
	u := identity.User{ID: "r", IsRoot: true}
	if !RequestIsAgent(context.Background()) || RequestIsPerson(context.Background()) || !RootAuthority(context.Background(), u) {
		t.Fatal("outside request")
	}
	person := WithRequestCredential(context.Background(), RequestCredential{})
	if !RequestIsPerson(person) {
		t.Fatal("person")
	}
	agent := WithRequestCredential(person, RequestCredential{Agent: true, RootWithheld: true})
	if RootAuthority(agent, u) || !RequestIsAgent(agent) {
		t.Fatal("withheld")
	}
	if RootRefusal(agent).Error() == RootRefusal(person).Error() {
		t.Fatal("refusal distinction")
	}
	a := Automation(u, "workflow")
	if a.RealUser.ID != u.ID || a.ManagedSessionID != nil || a.MCPOnly || a.IsScoped() {
		t.Fatal(a)
	}
}

type testCredential string

func (c testCredential) OwnerID() string { return string(c) }
func TestCoreOwnedCredential(t *testing.T) {
	owner := identity.User{ID: "owner"}
	other := identity.User{ID: "other"}
	root := identity.User{ID: "root", IsRoot: true}
	for _, u := range []identity.User{owner, root} {
		if e := AuthorizeOwner(testCredential("owner"), u); e != nil {
			t.Fatal(e)
		}
	}
	if e := AuthorizeOwner(testCredential("owner"), other); e == nil {
		t.Fatal("foreign account")
	}
}
