package authhttp_test

import (
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/authhttp"
)

// A deliberately absent adapter remains an internal wiring error. Full daemon
// composition instead owns a concrete mailer, whose missing-sender error is400.
func TestShareExtendExplicitlyAbsentMailerErrors(t *testing.T) {
	f := setupWith(t, func(o *authhttp.Options) { o.Mailer = nil })
	if f.options.Mailer != nil {
		t.Fatal("fixture must explicitly omit the sender adapter")
	}
	token, _, _ := f.otpShare(t)
	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		t.Fatal(err)
	}
	w := f.call(t, "POST", "/api/v1/share/extend", string(body), "")
	status(t, w, 500)
	if !strings.Contains(w.Body.String(), "OTP sender adapter is not configured") {
		t.Fatal("unconfigured mailer pretended to send", w.Body.String())
	}
}
