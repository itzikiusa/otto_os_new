package browser

import (
	"testing"

	"otto/internal/desktop/bridge"
)

func TestSurfaceNavigateRejectsSchemesRejectedByExistingBrowser(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("url-policy")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	f.open("open", lifetime, *resumed.Epoch, "1")
	args := commandArgs("navigate", lifetime, *resumed.Epoch, "2", "navigate", "t0")
	args["url"] = "javascript:alert(1)"
	_, expected := ParseURL(args["url"].(string))
	if expected == nil {
		t.Fatal("control URL must be rejected by the existing URL policy")
	}
	_, err := f.dispatch("browser_surface_command", args)
	if err == nil || err.Error() != expected.Error() {
		t.Fatalf("managed navigate bypassed existing URL policy: %v; want %v", err, expected)
	}
	if f.platform.count("navigate") != 0 {
		t.Fatal("rejected scheme reached native navigation")
	}
}

func TestSurfaceNavigateUsesExistingCanonicalURL(t *testing.T) {
	f := newSurfaceFixture(t, true)
	lifetime := f.begin("url-canonical")
	resumed := f.transition("resume", lifetime, "1", "resumed", false)
	f.open("open", lifetime, *resumed.Epoch, "1")
	const input = "HTTPS://EXAMPLE.INVALID:443/a/../next"
	expected, err := ParseURL(input)
	if err != nil {
		t.Fatal(err)
	}
	args := commandArgs("navigate", lifetime, *resumed.Epoch, "2", "navigate", "t0")
	args["url"] = input
	if _, err := f.dispatch("browser_surface_command", args); err != nil {
		t.Fatal(err)
	}
	scope := surfaceScope{bridge.EventTarget{ViewID: f.frame.ViewID, Generation: f.frame.Generation}, lifetime}
	tab, ok := f.platform.copyTab(scope, "t0")
	if !ok || tab.URL != expected {
		t.Fatalf("native URL %q; existing canonical policy requires %q", tab.URL, expected)
	}
}
