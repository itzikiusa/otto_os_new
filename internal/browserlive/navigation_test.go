package browserlive

import (
	"context"
	"errors"
	"otto/internal/netguard"
	"testing"
)

func TestNavigationTargetsAreVettedSource(t *testing.T) {
	for _, tc := range []struct {
		url  string
		kind LiveErrorKind
	}{{"file:///etc/passwd", LiveInvalid}, {"javascript:alert(1)", LiveInvalid}, {"http://127.0.0.1:7700/api/v1/sessions", LiveBlocked}, {"http://169.254.169.254/", LiveBlocked}} {
		_, e := ValidateNavURL(context.Background(), tc.url, &netguard.Guard{})
		var le *LiveError
		if !errors.As(e, &le) || le.Kind != tc.kind {
			t.Fatal(tc.url, e)
		}
	}
	if got, e := ValidateNavURL(context.Background(), "https://8.8.8.8/", &netguard.Guard{}); e != nil || got != "https://8.8.8.8/" {
		t.Fatal(got, e)
	}
}
