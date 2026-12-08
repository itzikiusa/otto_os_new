package k8shttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/k8s"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogHTTPPrivateProcessHeadersAndIdleRevocation(t *testing.T) {
	f := registry(t, fixtureExecutor(func(context.Context, k8s.Invocation) (k8s.CLIOutput, error) { return k8s.CLIOutput{Stdout: `{}`}, nil }))
	w := f.req("POST", "clusters", `{"name":"logs","context_name":"ctx"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	bin := filepath.Join(f.srv.DataDir(), "bin")
	if e := os.MkdirAll(bin, 0700); e != nil {
		t.Fatal(e)
	}
	program := filepath.Join(bin, "kubectl")
	if e := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'private log\\n'\nfor arg in \"$@\"; do\n if [ \"$arg\" = '-f' ]; then exec /bin/sleep 30; fi\ndone\n"), 0700); e != nil {
		t.Fatal(e)
	}
	h, e := NewLogs(LogsOptions{RegistryOptions: RegistryOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Store: f.store, Clusters: f.srv}, Runner: k8s.LogRunner{Environment: []string{}}})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	w = f.req("GET", "clusters/"+c.ID+"/pods/shop/web/logs?tail=4", "")
	if w.Code != 200 || w.Body.String() != "private log\n" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Header().Get("X-Accel-Buffering") != "no" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatal(w.Code, w.Body.String(), w.Header())
	}
	w = f.req("HEAD", "clusters/"+c.ID+"/pods/shop/web/logs?follow=true", "")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		tail   string
		status int
		text   string
	}{{"pods/shop/--bad/logs", 400, "invalid Kubernetes pod name"}, {"logs?ns=shop&selector=app%3Dweb&tail=oops", 400, "tail: invalid digit found in string"}, {"logs?ns=shop", 400, "missing field `selector`"}, {"pods/shop/web/logs?follow=yes", 400, "provided string was not `true` or `false`"}} {
		w = f.req("GET", "clusters/"+c.ID+"/"+tc.tail, "")
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	server := httptest.NewServer(h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/v1/k8s/clusters/"+c.ID+"/pods/shop/web/logs?follow=true", nil)
	resp, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	first := make([]byte, len("private log\n"))
	if _, e = io.ReadFull(resp.Body, first); e != nil || string(first) != "private log\n" {
		t.Fatal(string(first), e)
	}
	if _, e = f.store.Writer.ExecContext(ctx, `UPDATE users SET disabled=1 WHERE id=?`, f.a.EffectiveUser.ID); e != nil {
		t.Fatal(e)
	}
	rest, e := io.ReadAll(resp.Body)
	if e != nil || len(rest) != 0 {
		t.Fatal(string(rest), e)
	}
}
