package telemetryhttp

import "testing"

func TestReviewWindowDiagnosticRetainsSourceFieldPath(t *testing.T) {
	h, _, _ := fixture(t, true)
	for _, c := range []struct{ q, want string }{{"hours=no", "Failed to deserialize query string: hours: invalid digit found in string"}, {"hours=", "Failed to deserialize query string: hours: cannot parse integer from empty string"}, {"hours=4294967296", "Failed to deserialize query string: hours: number too large to fit in target type"}} {
		w := request(h, "GET", "/telemetry/overview?"+c.q, "", "")
		if w.Code != 400 || w.Body.String() != c.want {
			t.Fatal(c.q, w.Code, w.Body.String(), "want", c.want)
		}
	}
}
