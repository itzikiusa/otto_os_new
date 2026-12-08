package sessionhttp

import (
	"testing"
)

func TestSourcePageFormVisitationAndUnsignedBounds(t *testing.T) {
	for _, c := range []struct {
		raw          string
		after, limit uint64
		detail       string
	}{
		{"", 0, 200, ""}, {"after=7&limit=0", 7, 0, ""}, {"limit=%2B5", 0, 5, ""}, {"unknown=%FF&after=2", 2, 200, ""}, {"unknown=%GG&limit=3", 0, 3, ""},
		{"limit=x&limit=2", 0, 0, "limit: invalid digit found in string"}, {"limit=2&limit=x", 0, 0, "duplicate field `limit`"}, {"after=&after=2", 0, 0, "after: cannot parse integer from empty string"}, {"limit=18446744073709551616", 0, 0, "limit: number too large to fit in target type"},
	} {
		a, l, e := page(c.raw)
		if c.detail == "" {
			if e != nil || a != c.after || l != c.limit {
				t.Fatalf("%q: %d %d %v", c.raw, a, l, e)
			}
		} else if e == nil || e.Error() != "Failed to deserialize query string: "+c.detail {
			t.Fatalf("%q: %v", c.raw, e)
		}
	}
}
