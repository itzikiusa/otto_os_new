package promptguard

import (
	"bytes"
	"testing"
)

func TestExactSourceApprovalTable(t *testing.T) {
	for _, x := range []struct{ provider, text, want string }{{"claude", "do you trust the files in this folder", "1\r"}, {"claude", "trust this folder", ""}, {"codex", "allow codex to work in this folder", "\r"}, {"codex", "trust this directory", "\r"}, {"agy", "allow access to this folder", "\r"}, {"custom", "trust the authors of this folder", "y\r"}, {"custom", "allow these servers to start", "y\r"}, {"shell", "trust this folder press enter to continue", ""}, {"claude", "press enter to retry", "\r"}, {"codex", "do you want to proceed", ""}, {"custom", "ordinary work", ""}} {
		if got := DetectApproval(x.provider, x.text); !bytes.Equal(got, []byte(x.want)) {
			t.Fatalf("%s %q=%q want%q", x.provider, x.text, got, x.want)
		}
	}
	a := DetectApproval("claude", "press enter to continue")
	a[0] = 'x'
	if string(DetectApproval("claude", "press enter to continue")) != "\r" {
		t.Fatal("caller mutated shared approval keys")
	}
}
