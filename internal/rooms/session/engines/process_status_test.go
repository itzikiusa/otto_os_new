package engines

import "testing"

func TestSourceNumericProcessExitDiagnostic(t *testing.T) {
	for _, code := range []int{0, 1, 255} {
		want := map[int]string{0: "exit status: 0", 1: "exit status: 1", 255: "exit status: 255"}[code]
		if got := sourceProcessStatus(code, "unused"); got != want {
			t.Fatalf("numeric exit %d: got %q want %q", code, got, want)
		}
	}
	if got := sourceProcessStatus(-1, "signal: killed"); got != "signal: killed" {
		t.Fatalf("non-numeric diagnostic changed: %q", got)
	}
}
