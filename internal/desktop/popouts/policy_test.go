package popouts

import (
	"strings"
	"testing"
)

func TestSourceRoutesPreserveAllowedModulesAndByteLimit(t *testing.T) {
	for _, route := range []string{"agents/01J8ZX0N7Q2R4T6V8X0Z2B4D6F", "database/01H/tab/3", "git/01H/pr/42", "design/artifact/01J?version=3", "vault/notes/My%20Note.md", "settings/appearance", "mcp/activity", "barista", "?bar", "?tray", "share/secret", strings.Repeat("a", 512)} {
		if !routeOK(route) {
			t.Errorf("source route rejected: %q", route)
		}
	}
	for _, route := range []string{"", "agents/x'; alert(1);//", "agents/x\"", "a\\b", "a b", "a\nb", "a<script>", "a#b", "/etc/passwd", "../x", "s", "s/01J/token", "bar", "tray", "tray?x=1", "bar/anything", "a/../b", "é", strings.Repeat("a", 513)} {
		if routeOK(route) {
			t.Errorf("source forbidden route accepted: %q", route)
		}
	}
}
func TestSourceRouteNormalizationAndTitles(t *testing.T) {
	for raw, want := range map[string]string{"#/git/1": "git/1", "/git/1": "git/1", "  git/1 ": "git/1", "##///git/1": "git/1", "\u2003#/home\u2003": "home"} {
		if got := normalizeRoute(raw); got != want {
			t.Errorf("normalize %q =%q, want%q", raw, got, want)
		}
	}
	if cleanTitle(nil) != "Otto" {
		t.Fatal("missing title fallback")
	}
	for raw, want := range map[string]string{"  ": "Otto", "DB\n— orders": "DB— orders", "\x00\x7f\u0085Home": "Home", strings.Repeat("界", 125): strings.Repeat("界", 120)} {
		title := raw
		if got := cleanTitle(&title); got != want {
			t.Errorf("clean title %q =%q, want%q", raw, got, want)
		}
	}
}
