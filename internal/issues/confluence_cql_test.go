package issues

import (
	"strings"
	"testing"
)

func TestSourceConfluenceCQL(t *testing.T) {
	dev := "DEV"
	empty := ""
	cases := []struct {
		name    string
		space   *string
		q       string
		yes, no []string
	}{
		{"test_cql_all_digits_is_id_lookup", nil, "12345", []string{"id=12345"}, []string{"title ~"}},
		{"test_cql_digits_with_space_key_still_id_lookup", &dev, "99", []string{"id=99"}, []string{"title ~"}},
		{"test_cql_name_with_space_key", &dev, "onboarding guide", []string{`space="DEV"`, `title ~ "onboarding guide"`, "type=page"}, nil},
		{"test_cql_name_without_space_key", nil, "release notes", []string{"type=page", "title ~"}, []string{"space="}},
		{"test_cql_name_empty_space_key_treated_as_none", &empty, "api design", []string{"title ~"}, []string{"space="}},
		{"test_cql_escapes_double_quote_in_query", nil, `say "hello"`, []string{`\"hello\"`}, nil},
		{"test_cql_escapes_backslash_in_query", nil, `path\to`, []string{`\\`}, nil},
		{"test_cql_trims_whitespace_from_query", nil, "  onboard  ", []string{`title ~ "onboard"`}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := BuildPageCQL(c.space, c.q)
			for _, s := range c.yes {
				if !strings.Contains(got, s) {
					t.Errorf("missing%q: %s", s, got)
				}
			}
			for _, s := range c.no {
				if strings.Contains(got, s) {
					t.Errorf("unexpected%q: %s", s, got)
				}
			}
		})
	}
	if got := BuildPageTextCQL(&dev, `say "hi"`); got != `type=page and space="DEV" and (title ~ "say \"hi\"" or text ~ "say \"hi\"")` {
		t.Fatal(got)
	}
	if got := BuildPageTextCQL(nil, "42"); got != "type=page and id=42" {
		t.Fatal(got)
	}
}
