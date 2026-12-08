package agentrun

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourceBlockingReturnsValueAndReraisesPanic(t *testing.T) {
	if got := Blocking(func() int { return 2 + 2 }); got != 4 {
		t.Fatal(got)
	}
	path := filepath.Join(t.TempDir(), "result")
	if e := os.WriteFile(path, []byte("actual private IO"), 0600); e != nil {
		t.Fatal(e)
	}
	if got := Blocking(func() string {
		b, e := os.ReadFile(path)
		if e != nil {
			panic(e)
		}
		return string(b)
	}); got != "actual private IO" {
		t.Fatal(got)
	}
	defer func() {
		if recovered := recover(); recovered != "boom" {
			t.Fatalf("panic not reraised: %v", recovered)
		}
	}()
	Blocking(func() int { panic("boom") })
}
