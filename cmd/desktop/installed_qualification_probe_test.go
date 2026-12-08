//go:build darwin && cgo && otto_installed_qualification

package main

import (
	"strings"
	"testing"
)

// Test the actual Go guard, including the literal-backslash form that would
// result from accidentally double escaping a raw regexp string.
func TestInstalledQualificationLabelControls(t *testing.T) {
	for _, test := range []struct {
		name, label string
		want        bool
	}{
		{"zero nonce", "com.otto.rewrite.qual." + strings.Repeat("0", 32), true},
		{"lowercase hex nonce", "com.otto.rewrite.qual.0123456789abcdef0123456789abcdef", true},
		{"original label", "com.otto", false},
		{"original bundle", "com.otto.app", false},
		{"rewrite daemon", "com.otto.rewrite.daemon", false},
		{"short nonce", "com.otto.rewrite.qual." + strings.Repeat("a", 31), false},
		{"long nonce", "com.otto.rewrite.qual." + strings.Repeat("a", 33), false},
		{"uppercase nonce", "com.otto.rewrite.qual." + strings.Repeat("A", 32), false},
		{"nonhex nonce", "com.otto.rewrite.qual." + strings.Repeat("g", 32), false},
		{"unescaped separator lookalike", "comXottoXrewriteXqualX" + strings.Repeat("a", 32), false},
		{"literal backslashes", `com\.otto\.rewrite\.qual\.` + strings.Repeat("a", 32), false},
		{"prefixed label", "xcom.otto.rewrite.qual." + strings.Repeat("a", 32), false},
		{"newline suffix", "com.otto.rewrite.qual." + strings.Repeat("a", 32) + "\n", false},
		{"NUL suffix", "com.otto.rewrite.qual." + strings.Repeat("a", 32) + "\x00", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := qualificationLabel.MatchString(test.label); got != test.want {
				t.Fatalf("actual Go qualification label guard=%v want %v", got, test.want)
			}
		})
	}
}
