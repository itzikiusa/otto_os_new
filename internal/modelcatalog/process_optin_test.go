package modelcatalog

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only actual private process fixture. Ordinary package tests never discover
// or execute any installed provider binary.
func TestCoordinatorActualPrivateAGYProbe(t *testing.T) {
	if os.Getenv("OTTO_MODELCATALOG_TEST_PROCESS") != "1" {
		t.Skip("root-only actual process gate")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "agy")
	script := "#!/bin/sh\n[ \"$1\" = models ] || exit 31\n[ \"$TERM\" = dumb ] || exit 32\nif read x; then exit 33; fi\nprintf 'gemini-fixture\\tPrivate Model\\n'\n"
	if e := os.WriteFile(p, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	out, e := probeAGY(context.Background(), []string{"PATH=" + dir})
	if e != nil || len(out) != 1 || out[0].ID != "gemini-fixture" || out[0].Label != "Private Model" {
		t.Fatal(out, e)
	}
	if e = os.WriteFile(p, []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, e = probeAGY(ctx, []string{"PATH=" + dir})
	if e == nil || !strings.Contains(e.Error(), "deadline") || time.Since(started) > 2*time.Second {
		t.Fatal("private child not canceled/joined", e, time.Since(started))
	}
}
