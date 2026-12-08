package main

import (
	"reflect"
	"testing"
)

func TestDisposableDaemonLifetimeRequiresExactExplicitArgv(t *testing.T) {
	for _, input := range [][]string{nil, {}, {"--version"}, {"desktop-owned"}, {"mcp-tools"}, {"pty-holder"}, {"e2e-disposable", "extra"}, {"--e2e-disposable"}} {
		original := append([]string(nil), input...)
		args, retire := daemonLifetimeArgs(input)
		if retire || !reflect.DeepEqual(args, input) {
			t.Fatalf("ordinary/helper arguments acquired disposable lifetime: input=%q args=%q retire=%v", input, args, retire)
		}
		if len(input) != len(original) {
			t.Fatal("selector mutated caller arguments")
		}
	}
	args, retire := daemonLifetimeArgs([]string{"e2e-disposable"})
	if !retire || len(args) != 0 {
		t.Fatalf("explicit disposable lifetime not selected: %q %v", args, retire)
	}
}

func TestAmbientE2EDoesNotChangeOrdinaryDaemonLifetime(t *testing.T) {
	t.Setenv("OTTO_E2E", "1")
	args, retire := daemonLifetimeArgs(nil)
	if retire || len(args) != 0 {
		t.Fatal("ambient E2E flag changed persistent restart policy")
	}
}
