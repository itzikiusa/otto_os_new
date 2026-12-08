package sftp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls []Command
	fn    func(context.Context, Command) (Output, error)
}

func (f *fakeRunner) Run(ctx context.Context, c Command) (Output, error) {
	f.mu.Lock()
	f.calls = append(f.calls, c)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		out, err := fn(ctx, c)
		if err == nil && c.Stdout != nil {
			_, err = c.Stdout.Write(out.Stdout)
			out.Stdout = nil
		}
		return out, err
	}
	return Output{}, nil
}
func str(s string) *string { return &s }
func newTestSession(t *testing.T, f *fakeRunner, p Params) *Session {
	t.Helper()
	s, e := NewSession(Options{Params: p, TempDir: t.TempDir(), Runner: f})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := s.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return s
}
func TestSourceArgsAndLazyPrivateControlDirectory(t *testing.T) {
	port := uint16(2222)
	f := &fakeRunner{}
	s := newTestSession(t, f, Params{Host: "h.example.com", Port: &port, User: str("deploy"), IdentityFile: str("/home/me/.ssh/id_ed25519"), Jump: str("gateway.example.com,bastion.example.com")})
	args := s.BaseArgs()
	if len(f.calls) != 0 {
		t.Fatal("constructor dialed")
	}
	for _, v := range []string{"BatchMode=yes", "StrictHostKeyChecking=accept-new", "ControlPersist=60s", "ConnectTimeout=12", "ServerAliveInterval=15", "ServerAliveCountMax=2", "ControlPath=" + s.controlPath} {
		found := false
		for _, arg := range args {
			found = found || arg == v
		}
		if !found {
			t.Fatal(v, args)
		}
	}
	for flag, want := range map[string]string{"-P": "2222", "-i": "/home/me/.ssh/id_ed25519", "-J": "gateway.example.com,bastion.example.com"} {
		for i, arg := range args {
			if arg == flag {
				if i+1 >= len(args) || args[i+1] != want {
					t.Fatal(args)
				}
				break
			} else if i == len(args)-1 {
				t.Fatal(flag, args)
			}
		}
	}
	if len(args) < 2 || args[0] != "-b" || args[1] != "-" || args[len(args)-2] != "--" || args[len(args)-1] != "deploy@h.example.com" {
		t.Fatal(args)
	}
	info, e := os.Stat(s.controlDir)
	if e != nil || info.Mode().Perm() != 0700 {
		t.Fatal(info, e)
	}
	s2 := newTestSession(t, &fakeRunner{}, Params{Host: "h"})
	for _, a := range s2.BaseArgs() {
		if a == "-P" || a == "-i" || a == "-J" {
			t.Fatal(s2.BaseArgs())
		}
	}
}

func TestCurrentSingleJumpUsesTheExplicitIdentityAndKeepsLiteralValues(t *testing.T) {
	args := jumpArgs("deploy@bastion.example.com:2222", str("/fixture/key's %name"))
	if len(args) != 2 || args[0] != "-o" || !strings.HasPrefix(args[1], `ProxyCommand=ssh -i '/fixture/key'\''s %%name' -o IdentitiesOnly=yes`) || !strings.HasSuffix(args[1], ` -p 2222 -W %h:%p -- 'deploy@bastion.example.com'`) {
		t.Fatal(args)
	}
}

func TestCurrentTransportRejectsMalformedProfileAndUsesLiteralDashPaths(t *testing.T) {
	for _, p := range []Params{
		{Host: "-alias"}, {Host: "host", User: str("-user")}, {Host: "host", Jump: str("a,,b")}, {Host: "host", IdentityFile: str("a\nb")},
	} {
		if err := p.validate(); err == nil {
			t.Fatal("invalid profile was accepted")
		}
	}
	if q, err := quotePath("-a"); err != nil || q != `"./-a"` {
		t.Fatal(q, err)
	}
}
func TestSourceOperationsBatchAndOutput(t *testing.T) {
	f := &fakeRunner{fn: func(ctx context.Context, c Command) (Output, error) {
		if d, ok := ctx.Deadline(); !ok || time.Until(d) <= 0 {
			t.Fatal("missing bound")
		}
		switch string(c.Input) {
		case "pwd\n":
			return Output{Stdout: []byte("Remote working directory: /home/me\n")}, nil
		case "cd \"/a b\"\nls -la\n":
			return Output{Stdout: []byte("-rw-r--r-- 1 a b 42 Jan 2 12:00 x\n")}, nil
		default:
			return Output{}, nil
		}
	}}
	s := newTestSession(t, f, Params{Host: "h"})
	if got, e := s.Pwd(context.Background()); e != nil || got != "/home/me" {
		t.Fatal(got, e)
	}
	v, cut, e := s.ListCapped(context.Background(), "/a b", MaxListEntries)
	if e != nil || cut || len(v) != 1 || v[0].Size != 42 {
		t.Fatal(v, cut, e)
	}
	if e = s.Upload(context.Background(), "/local x", "/remote y"); e != nil {
		t.Fatal(e)
	}
	if got := string(f.calls[len(f.calls)-1].Input); got != "put \"/local x\" \"/remote y\"\n" {
		t.Fatal(got)
	}
	if e = s.Rename(context.Background(), "a", "b"); e != nil {
		t.Fatal(e)
	}
	if got := string(f.calls[len(f.calls)-1].Input); got != "rename \"a\" \"b\"\n" {
		t.Fatal(got)
	}
}
func TestSourceDiagnosedFailureAndProbeBounds(t *testing.T) {
	f := &fakeRunner{fn: func(_ context.Context, c Command) (Output, error) {
		return Output{ExitCode: 1, Status: "exit status: 1", Stderr: []byte("Warning: Permanently added x\nPermission denied (publickey).\n")}, nil
	}}
	s := newTestSession(t, f, Params{Host: "h"})
	if _, e := s.Pwd(context.Background()); e == nil || !strings.Contains(e.Error(), "Permission denied (publickey). — the server rejected") {
		t.Fatal(e)
	}
	f.fn = func(_ context.Context, c Command) (Output, error) {
		if c.OutputLimit != 32768 {
			t.Fatal(c)
		}
		return Output{Stdout: []byte(strings.Repeat("x", 32769))}, nil
	}
	if _, e := s.FileSize(context.Background(), "/stage"); e == nil {
		t.Fatal("probe budget ignored")
	}
	f.fn = func(_ context.Context, c Command) (Output, error) {
		if string(c.Input) != "@ls -ln \"/stage\"\n" {
			t.Fatal(string(c.Input))
		}
		return Output{Stdout: []byte("-rw-r--r-- 1 1 1 321 Sep 13 10:00 /stage\n")}, nil
	}
	if n, e := s.FileSize(context.Background(), "/stage"); e != nil || n != 321 {
		t.Fatal(n, e)
	}
}
func TestPrefixCancellationJoinsBeforeReturning(t *testing.T) {
	local := filepath.Join(t.TempDir(), "file")
	var joined atomic.Bool
	f := &fakeRunner{fn: func(ctx context.Context, c Command) (Output, error) {
		if e := os.WriteFile(local, []byte("123456"), 0600); e != nil {
			return Output{}, e
		}
		<-ctx.Done()
		joined.Store(true)
		return Output{}, ctx.Err()
	}}
	s := newTestSession(t, f, Params{Host: "h"})
	cut, e := s.DownloadPrefix(context.Background(), "/huge", local, 3)
	if e != nil || !cut || !joined.Load() {
		t.Fatal(cut, e, joined.Load())
	}
}

func TestPrefixHonorsCallerCancellationWhileJoining(t *testing.T) {
	caller, stopCaller := context.WithCancel(context.Background())
	defer stopCaller()
	local := filepath.Join(t.TempDir(), "file")
	fixture := &fakeRunner{fn: func(ctx context.Context, _ Command) (Output, error) {
		if err := os.WriteFile(local, []byte("123456"), 0600); err != nil {
			return Output{}, err
		}
		<-ctx.Done()
		stopCaller()
		return Output{}, ctx.Err()
	}}
	session := newTestSession(t, fixture, Params{Host: "h"})
	cut, err := session.DownloadPrefix(caller, "/huge", local, 3)
	if cut || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled preview reported cut=%t, err=%v", cut, err)
	}
}

func TestCloseCancelsAndJoinsAcceptedOperation(t *testing.T) {
	started := make(chan struct{})
	f := &fakeRunner{fn: func(ctx context.Context, c Command) (Output, error) {
		close(started)
		<-ctx.Done()
		return Output{}, ctx.Err()
	}}
	s := newTestSession(t, f, Params{Host: "h"})
	done := make(chan error, 1)
	go func() { _, e := s.Pwd(context.Background()); done <- e }()
	<-started
	if e := s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if _, e := os.Stat(s.controlDir); !os.IsNotExist(e) {
		t.Fatal("private control dir retained", e)
	}
	if _, e := s.Pwd(context.Background()); e == nil {
		t.Fatal("admitted after close")
	}
}
