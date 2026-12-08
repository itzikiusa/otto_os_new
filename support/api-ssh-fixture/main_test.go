package main

import "testing"

func TestFixtureOnlyPrivateEndpoints(t *testing.T) {
	for _, input := range []string{"remote.invalid:22", "127.0.0.1:0", "127.0.0.1:65536", "localhost:123", "[::1]:123", "127.0.0.1:abc"} {
		if privateTarget(input) {
			t.Fatal(input)
		}
	}
	if !privateTarget("127.0.0.1:12345") {
		t.Fatal("private peer refused")
	}
	for _, args := range [][]string{nil, {"-D", "localhost:12"}, {"-D", "127.0.0.1:0"}, {"-D", "127.0.0.1:10", "-D", "127.0.0.1:11"}} {
		if value, err := forwardingAddress(args); err == nil {
			t.Fatal(value, args)
		}
	}
	if value, err := forwardingAddress([]string{"-N", "-D", "127.0.0.1:12345", "fixture@jump.invalid"}); err != nil || value != "127.0.0.1:12345" {
		t.Fatal(value, err)
	}
}
