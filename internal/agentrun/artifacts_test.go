package agentrun

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceFenceFirstLanguageTrimmed(t *testing.T) {
	for _, c := range []struct {
		raw, lang, want string
		ok              bool
	}{
		{"Built it.\n\n```html\n<!doctype html><body>hi</body>\n```\n```html\nx\n```", "html", "<!doctype html><body>hi</body>", true},
		{"```mermaid\nflowchart TD\n  A-->B\n```", "mermaid", "flowchart TD\n  A-->B", true},
		{"no fence", "html", "", false}, {"```json\n  \n```", "json", "", false}, {"```json\n{\"a\":1}", "json", "", false},
	} {
		if got, ok := ExtractFenced(c.raw, c.lang); got != c.want || ok != c.ok {
			t.Fatalf("%q %v", got, ok)
		}
	}
}
func TestSourceStatGateReadsOnlyLengthOrMtimeChanges(t *testing.T) {
	p := filepath.Join(t.TempDir(), "design.html")
	var gate StatGate
	if got := gate.Poll(p, 100); got.Kind != FileMissing {
		t.Fatal(got)
	}
	write := func(s string) {
		t.Helper()
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("one")
	if got := gate.Poll(p, 100); got.Kind != FileChanged || string(got.Bytes) != "one" {
		t.Fatal(got)
	}
	if got := gate.Poll(p, 100); got.Kind != FileUnchanged {
		t.Fatal(got)
	}
	write("three")
	if got := gate.Poll(p, 100); got.Kind != FileChanged || string(got.Bytes) != "three" {
		t.Fatal(got)
	}
	write("THREE")
	future := time.Now().Add(5 * time.Second)
	if e := os.Chtimes(p, future, future); e != nil {
		t.Fatal(e)
	}
	if got := gate.Poll(p, 100); got.Kind != FileChanged || string(got.Bytes) != "THREE" {
		t.Fatal(got)
	}
	write(string(make([]byte, 200)))
	if got := gate.Poll(p, 100); got.Kind != FileTooLarge || got.Size != 200 {
		t.Fatal(got)
	}
	if got := gate.Poll(p, 100); got.Kind != FileUnchanged {
		t.Fatal(got)
	}
}
