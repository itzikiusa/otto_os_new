package gitservice

import (
	"strings"
	"testing"
)

func TestMCPEvidenceSourceArgvAndBoundedDraining(t *testing.T) {
	for _, args := range [][]string{{"status", "--porcelain"}, {"diff", "--stat", "HEAD"}, {"log", "-n", "20", "--pretty=format:%h %an %ad %s", "--date=short", "feature/x"}} {
		if !mcpEvidenceArguments(args) {
			t.Fatal(args)
		}
	}
	for _, args := range [][]string{{"status"}, {"diff", "--stat", "--output=/tmp/evil"}, {"log", "-n", "20", "--pretty=format:%h %an %ad %s", "--date=short", "--evil"}, {"log", "-n", "20", "--pretty=format:%h %an %ad %s", "--date=short", "a..b"}} {
		if mcpEvidenceArguments(args) {
			t.Fatal(args)
		}
	}
	w := &mcpEvidencePrefix{}
	p := []byte(strings.Repeat("界", 50000))
	for i := 0; i < 4; i++ {
		n, e := w.Write(p)
		if n != len(p) || e != nil {
			t.Fatal(n, e)
		}
	}
	if len(w.bytes) != 32004 {
		t.Fatal(len(w.bytes))
	}
	if string(w.bytes) != string(p[:32004]) {
		t.Fatal("prefix changed")
	}
}
