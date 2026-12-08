package oauth

import (
	"context"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceS256MatchesRFC7636Vector(t *testing.T) {
	if Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk") != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatal("S256")
	}
}
func TestSourceVerifierEntropyAndURLSafeEncoding(t *testing.T) {
	a, e := randomToken()
	if e != nil {
		t.Fatal(e)
	}
	if len(a) != 43 {
		t.Fatal(len(a))
	}
	for _, c := range a {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			t.Fatal("encoding")
		}
	}
	b, e := randomToken()
	if e != nil || a == b {
		t.Fatal("entropy", e)
	}
}
func TestSourceCallbackStateSingleUseAndExpiry(t *testing.T) {
	s := &Service{flows: map[string]*flow{}}
	s.flows["s"] = &flow{created: time.Now(), status: "pending", verifier: "private"}
	if s.claim("s") == nil || s.claim("s") != nil {
		t.Fatal("state replay")
	}
	s.flows["old"] = &flow{created: time.Now().Add(-601 * time.Second), status: "pending"}
	if s.claim("old") != nil {
		t.Fatal("expired state")
	}
}
func TestSourceFreshActorReloadsDemotionAndDisabled(t *testing.T) {
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	u, e := identity.New(store).Create(ctx, "privateoauth", "private-fixture-hash", "User", true)
	if e != nil {
		t.Fatal(e)
	}
	s := &Service{store: store}
	a, e := s.freshActor(ctx, u.ID)
	if e != nil || !a.IsRoot {
		t.Fatal(e)
	}
	if _, e = store.Writer.Exec(`UPDATE users SET is_root=0 WHERE id=?`, u.ID); e != nil {
		t.Fatal(e)
	}
	a, e = s.freshActor(ctx, u.ID)
	if e != nil || a.IsRoot {
		t.Fatal(e)
	}
	if _, e = store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id=?`, u.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.freshActor(ctx, u.ID); e == nil || !strings.Contains(e.Error(), "disabled") {
		t.Fatal(e)
	}
}
