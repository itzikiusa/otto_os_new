package designassist

import (
	"context"
	"os"
	"otto/internal/identity"
	"otto/internal/sourcetemp"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimeCloseCancelsAndJoinsActualBlockedReader(t *testing.T) {
	o := privateRuntimeOptions(t)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	o.Store.Reader.SetMaxOpenConns(1)
	held, e := o.Store.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	before := o.Store.Reader.Stats().WaitCount
	reply := make(chan error, 1)
	go func() { _, e := r.ListTurns(context.Background(), identity.User{ID: "u"}, "missing"); reply <- e }()
	deadline := time.Now().Add(time.Second)
	for o.Store.Reader.Stats().WaitCount == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if o.Store.Reader.Stats().WaitCount == before {
		t.Fatal("fixture did not establish actual blocked reader")
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = r.Close(closeCtx); e != nil {
		t.Fatal(e)
	}
	select {
	case e = <-reply:
		if e == nil {
			t.Fatal("blocked read succeeded")
		}
	case <-closeCtx.Done():
		t.Fatal("Close left admitted read")
	}
	if e = held.Close(); e != nil {
		t.Fatal(e)
	}
	var n int
	if e = o.Store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
}
func TestDoneMarkerUsesCapturedStandardRawRoot(t *testing.T) {
	for _, root := range []string{"", "/private/raw/../tmp", "/private/space temp/", string([]byte{'/', 0xff})} {
		want := root
		if want != "" && !strings.HasSuffix(want, "/") {
			want += "/"
		}
		want += "otto-design-done-ID.txt"
		if got := standardDonePath(root, "ID"); got != want {
			t.Fatalf("rawroot changed: %q != %q", got, want)
		}
	}
	standard, unused := t.TempDir(), t.TempDir()
	path, line := doneMarker(sourcetemp.Roots{Standard: standard, UTF8: unused})
	defer os.Remove(path)
	if filepath.Dir(path) != standard || !strings.Contains(line, "LAST OF ALL") || !strings.Contains(line, "`"+path+"`") {
		t.Fatal(path, line)
	}
	b, e := os.ReadFile(path)
	if e != nil || len(b) != 0 {
		t.Fatal(string(b), e)
	}
	entries, e := os.ReadDir(unused)
	if e != nil || len(entries) != 0 {
		t.Fatal("wrong temp interpretation used", entries, e)
	}
}
