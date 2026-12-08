package sftp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type localOpenSSH struct {
	native *OSRunner
	server string
}

func (r localOpenSSH) Run(ctx context.Context, command Command) (Output, error) {
	// Stdio mode uses only the fixture's local files and starts no SSH client.
	command.Program = "/usr/bin/sftp"
	command.Args = []string{"-b", "-", "-D", r.server}
	return r.native.Run(ctx, command)
}

func newLocalOpenSSH(t *testing.T) *Session {
	t.Helper()
	if testing.Short() {
		t.Skip("requires OpenSSH subprocesses")
	}
	if _, err := os.Stat("/usr/bin/sftp"); err != nil {
		t.Skip("system sftp client unavailable")
	}
	var server string
	for _, candidate := range []string{"/usr/libexec/sftp-server", "/usr/lib/openssh/sftp-server"} {
		if _, err := os.Stat(candidate); err == nil {
			server = candidate
			break
		}
	}
	if server == "" {
		t.Skip("system sftp-server unavailable")
	}
	return privateSession(t, localOpenSSH{native: NewOSRunner(nil), server: server})
}

func privateSession(t *testing.T, runner Runner) *Session {
	t.Helper()
	s, err := NewSession(Options{Params: Params{Host: "fixture.invalid"}, TempDir: t.TempDir(), Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

func TestOpenSSHNoReplaceAndLiteralNames(t *testing.T) {
	s := newLocalOpenSSH(t)
	ctx := context.Background()
	dir := t.TempDir()
	staged := filepath.Join(dir, ".otto-transfer-1.part")
	received := filepath.Join(dir, "  name with spaces  ")
	if err := os.WriteFile(staged, []byte("incoming"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(received, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if exists, err := s.Exists(ctx, received); err != nil || !exists {
		t.Fatalf("existing: %t, %v", exists, err)
	}
	if err := s.PublishNoReplace(ctx, staged, received); err == nil {
		t.Fatal("publication accepted an occupied destination")
	}
	if bytes, err := os.ReadFile(received); err != nil || string(bytes) != "existing" {
		t.Fatalf("destination changed: %q, %v", bytes, err)
	}
	newName := filepath.Join(dir, "literal [*] file")
	if exists, err := s.Exists(ctx, newName); err != nil || exists {
		t.Fatalf("missing: %t, %v", exists, err)
	}
	if err := s.PublishNoReplace(ctx, staged, newName); err != nil {
		t.Fatal(err)
	}
	if size, err := s.FileSize(ctx, newName); err != nil || size != 8 {
		t.Fatalf("staged size: %d, %v", size, err)
	}
	entries, truncated, err := s.ListCapped(ctx, dir, MaxListEntries)
	if err != nil || truncated {
		t.Fatalf("list truncated=%t, error=%v", truncated, err)
	}
	for _, path := range []string{received, newName} {
		if !slices.ContainsFunc(entries, func(e Entry) bool { return e.Name == filepath.Base(path) }) {
			t.Fatalf("missing literal path %q in %#v", path, entries)
		}
	}
}

func TestListingStopsRealChildAfterFirstExcessEntry(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a real subprocess to verify cancellation")
	}
	program := filepath.Join(t.TempDir(), "sftp-fixture")
	script := "#!/bin/sh\nprintf '%s\\n' '-rw-r--r-- 1 user group 1 Nov 29 12:00 first' '-rw-r--r-- 1 user group 1 Nov 29 12:00 second'\nexec /bin/sleep 30\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(Options{Params: Params{Host: "fixture.invalid"}, TempDir: t.TempDir(), Program: program})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	entries, truncated, err := s.ListCapped(ctx, "/fixture", 1)
	if err != nil || !truncated || len(entries) != 1 || entries[0].Name != "first" {
		t.Fatalf("entries=%#v truncated=%t error=%v", entries, truncated, err)
	}
}

func TestSFTPOrdinaryOutputKeepsLateDiagnosisWithinBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("requires a real subprocess with verbose output")
	}
	runner := NewOSRunner(nil)
	cmd := Command{
		Program: "/bin/sh",
		Args: []string{"-c", `
			/usr/bin/yes 'stdout batch output' | /usr/bin/head -c 1048576
			printf '%s\n' 'connect to bastion: Connection refused' >&2
			/usr/bin/yes 'debug synthetic banner' | /usr/bin/head -c 1048576 >&2
			printf '\n%s\n' 'fixture@127.0.0.1: Permission denied (publickey).' 'Connection closed' >&2
			exit 255
		`},
	}
	out, err := runner.Run(context.Background(), cmd)
	if err != nil || out.ExitCode != 255 {
		t.Fatalf("worker result: %d, %v", out.ExitCode, err)
	}
	if len(out.Stdout) > 64*1024 || len(out.Stderr) > 64*1024 {
		t.Errorf("retained stdout=%d bytes, stderr=%d bytes", len(out.Stdout), len(out.Stderr))
	}
	line, hint := diagnoseSSH(lossyUTF8(out.Stderr))
	if line != "fixture@127.0.0.1: Permission denied (publickey)." || hint == nil {
		t.Fatalf("lost explanatory line behind bounded capture: %q, %v", line, hint)
	}

	// Listings preserve the same diagnosis while draining their streaming output.
	cmd.Stdout = io.Discard
	out, err = runner.Run(context.Background(), cmd)
	if err != nil || out.ExitCode != 255 {
		t.Fatalf("worker result: %d, %v", out.ExitCode, err)
	}
	line, hint = diagnoseSSH(lossyUTF8(out.Stderr))
	if line != "fixture@127.0.0.1: Permission denied (publickey)." || hint == nil {
		t.Fatalf("listing lost explanatory line behind bounded capture: %q, %v", line, hint)
	}
}
