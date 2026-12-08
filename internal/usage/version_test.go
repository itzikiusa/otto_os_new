package usage

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestVersionSourceQueryThenBinaryFallback(t *testing.T) {
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "{\"v\":\"26.fixture\"}\n") }))
	v, e := ch.Version(context.Background())
	if e != nil || v != "ClickHouse server version 26.fixture" {
		t.Fatal(v, e)
	}
	fallback, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	dir := t.TempDir()
	bin := filepath.Join(dir, "version-fixture")
	if e = os.WriteFile(bin, []byte("#!/bin/sh\n[ \"$1\" = local ] && [ \"$2\" = --version ] || exit 31\nprintf '  private fixture version  \\nignored\\n'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	fallback.bin = bin
	v, e = fallback.Version(context.Background())
	if e != nil || v != "private fixture version" {
		t.Fatal(v, e)
	}
}
