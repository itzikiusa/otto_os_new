package app

import (
	"context"
	"otto/internal/desktop/profilestore"
	"testing"
)

// Actual profile flock ownership must transfer at the public selected entry,
// before validation can fail. These cases acquire no native/child runtime.
func TestSelectedNativeEntryEarlyFailuresReleaseTransferredProfile(t *testing.T) {
	for _, kind := range []string{"missing-prepared", "nil-context", "canceled", "missing-runner"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			profile, err := profilestore.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			defer profile.Close()
			ctx := context.Background()
			shell := &selectedOwnedNativeShell{run: func(context.Context, Boot, nativeRunCapabilities) error {
				t.Fatal("invalid selected boot reached native construction")
				return nil
			}}
			switch kind {
			case "nil-context":
				ctx = nil
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "missing-runner":
				shell.run = nil
			}
			if err := shell.RunSelected(ctx, SelectedOwnedBoot{Profile: profile}); err == nil {
				t.Fatal("incomplete selection fell back to normal boot")
			}
			if err := profile.Validate(); err == nil {
				t.Fatal("early selected entry retained transferred profile")
			}
			next, err := profilestore.Open(root)
			if err != nil {
				t.Fatal("early selected entry leaked actual flock", err)
			}
			defer next.Close()
			if next.Identifier() != profile.Identifier() {
				t.Fatal("early failure replaced named store identity")
			}
		})
	}
}
