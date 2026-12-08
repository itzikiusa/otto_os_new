package browserlive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
)

type fixtureFetcher struct {
	body   []byte
	length *uint64
	err    error
}

func (f fixtureFetcher) Open(context.Context, string) (*uint64, DownloadStream, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.length, &fixtureStream{body: f.body}, nil
}

type fixtureStream struct{ body []byte }

func (f *fixtureStream) Next(context.Context) ([]byte, error) {
	if len(f.body) == 0 {
		return nil, nil
	}
	n := 7
	if len(f.body) < n {
		n = len(f.body)
	}
	b := f.body[:n]
	f.body = f.body[n:]
	return b, nil
}
func (*fixtureStream) Close() error { return nil }

type fixtureExtractor struct {
	fail    bool
	missing bool
}

func (f fixtureExtractor) Extract(_ context.Context, archive, dest string) error {
	if f.fail {
		return errors.New("extract failure")
	}
	if f.missing {
		return os.MkdirAll(dest, 0700)
	}
	if e := os.MkdirAll(dest+"/bin", 0700); e != nil {
		return e
	}
	return os.WriteFile(dest+"/bin/chrome", []byte("#!/bin/sh\n"), 0600)
}
func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func TestInstallEngineSourceSuccess(t *testing.T) {
	root := t.TempDir()
	body := []byte("pretend this is a zip archive")
	n := uint64(len(body))
	p := Pin{Build: ChromeHeadlessShell, Version: "1.2.3", Size: n, Exe: "bin/chrome"}
	var states []InstallState
	exe, e := Install(context.Background(), root, p, digest(body), fixtureFetcher{body: body, length: &n}, fixtureExtractor{}, func(j InstallJob) { states = append(states, j.State) })
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(exe); e != nil {
		t.Fatal(e)
	}
	if !IsInstalled(root, p) {
		t.Fatal("missing marker")
	}
	if states[0] != InstallDownloading || states[len(states)-1] != InstallInstalled {
		t.Fatal(states)
	}
	for _, s := range []InstallState{InstallVerifying, InstallExtracting} {
		found := false
		for _, v := range states {
			found = found || s == v
		}
		if !found {
			t.Fatal(states)
		}
	}
	if _, e = os.Stat(ChromiumRoot(root) + "/1.2.3/chrome-headless-shell.zip.part"); !os.IsNotExist(e) {
		t.Fatal("partial archive remained")
	}
}
func TestInstallEngineSourceFailures(t *testing.T) {
	body := []byte(strings.Repeat("x", 64))
	for _, tc := range []struct {
		name      string
		size      uint64
		claim     *uint64
		hash      string
		extractor fixtureExtractor
		want      string
	}{
		{name: "checksum", size: 64, hash: digest([]byte("real archive")), want: "checksum mismatch"},
		{name: "claimed", size: 64, claim: func() *uint64 { n := uint64(65); return &n }(), hash: digest(body), want: "unexpected archive size"},
		{name: "large", size: 10, hash: digest(body), want: "larger than the pinned size"},
		{name: "short", size: 100, hash: digest(body), want: "truncated"},
		{name: "extract", size: 64, hash: digest(body), extractor: fixtureExtractor{fail: true}, want: "extract failure"},
		{name: "missing", size: 64, hash: digest(body), extractor: fixtureExtractor{missing: true}, want: "expected executable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			p := Pin{Build: ChromeHeadlessShell, Version: "1.2.3", Size: tc.size, Exe: "bin/chrome"}
			var last InstallJob
			_, e := Install(context.Background(), root, p, tc.hash, fixtureFetcher{body: body, length: tc.claim}, tc.extractor, func(j InstallJob) { last = j })
			if e == nil || !strings.Contains(e.Error(), tc.want) {
				t.Fatal(e)
			}
			if IsInstalled(root, p) {
				t.Fatal("installed invalid bytes")
			}
			if _, e = os.Stat(BuildDirectory(root, p)); !os.IsNotExist(e) {
				t.Fatal("installed directory exists")
			}
			if last.State != InstallFailed || last.Error == nil || last.FinishedAt == nil {
				t.Fatal(last)
			}
		})
	}
}
