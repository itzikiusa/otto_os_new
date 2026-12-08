package sshruntime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"otto/internal/sshplan"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixtureChild struct {
	once     sync.Once
	done     chan struct{}
	listener net.Listener
}

func (c *fixtureChild) Wait() error { <-c.done; return nil }
func (c *fixtureChild) Kill() error {
	c.once.Do(func() {
		if c.listener != nil {
			c.listener.Close()
		}
		close(c.done)
	})
	return nil
}
func quickOptions(s Starter) Options {
	return Options{Starter: s, ReadyTimeout: 150 * time.Millisecond, PollInterval: time.Millisecond, DrainTimeout: time.Millisecond}
}
func TestOwnBindLineRequiredBeforeAnyDial(t *testing.T) {
	calls := 0
	child := &fixtureChild{done: make(chan struct{})}
	o := quickOptions(StarterFunc(func(context.Context, sshplan.CommandSpec, io.Writer) (Process, error) { return child, nil }))
	o.Dial = func(context.Context, uint16) error { calls++; return nil }
	_, e := Open(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "db.fixture", 3306, o)
	if e == nil || calls != 0 {
		t.Fatal("foreign listener could receive credentials", calls, e)
	}
	select {
	case <-child.done:
	default:
		t.Fatal("timedout ssh not killed")
	}
}
func TestLocalAndSocksPlansReadinessAndClose(t *testing.T) {
	for _, socks := range []bool{false, true} {
		t.Run(strconv.FormatBool(socks), func(t *testing.T) {
			child := &fixtureChild{done: make(chan struct{})}
			var planned sshplan.CommandSpec
			dialed := false
			o := quickOptions(StarterFunc(func(_ context.Context, s sshplan.CommandSpec, w io.Writer) (Process, error) {
				planned = s
				port := forwardPort(t, s.Args)
				fmt.Fprintf(w, "debug1: Local forwarding listening on 127.0.0.1 port %d.\n", port)
				fmt.Fprintln(w, "fixture keepalive notice")
				return child, nil
			}))
			o.Dial = func(context.Context, uint16) error { dialed = true; return nil }
			var tunnel *Tunnel
			var e error
			if socks {
				tunnel, e = OpenSOCKS(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, o)
			} else {
				tunnel, e = Open(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "db.fixture", 3306, o)
			}
			if e != nil || !dialed || !tunnel.IsAlive() || tunnel.LocalHost() != "127.0.0.1" || tunnel.LocalPort() == 0 || planned.Program != "ssh" {
				t.Fatal(tunnel, e)
			}
			last := tunnel.LastStderr()
			if last == nil || *last != "fixture keepalive notice" {
				t.Fatal(last)
			}
			if e = tunnel.Close(); e != nil {
				t.Fatal(e)
			}
			if tunnel.IsAlive() {
				t.Fatal("closed child still alive")
			}
			if e = tunnel.Close(); e != nil {
				t.Fatal("close not idempotent", e)
			}
		})
	}
}
func forwardPort(t *testing.T, args []string) uint16 {
	t.Helper()
	for i, a := range args {
		if (a == "-L" || a == "-D") && i+1 < len(args) {
			parts := strings.Split(args[i+1], ":")
			n, e := strconv.ParseUint(parts[1], 10, 16)
			if e != nil {
				t.Fatal(e)
			}
			return uint16(n)
		}
	}
	t.Fatal(args)
	return 0
}
func TestRetryOnlyBindFailuresAndValidateBeforeSpawn(t *testing.T) {
	for _, bind := range []bool{false, true} {
		calls := 0
		o := quickOptions(StarterFunc(func(_ context.Context, _ sshplan.CommandSpec, w io.Writer) (Process, error) {
			calls++
			c := &fixtureChild{done: make(chan struct{})}
			if bind {
				fmt.Fprintln(w, "bind: Address already in use")
			} else {
				fmt.Fprintln(w, "user@jump: Permission denied (publickey).")
			}
			c.Kill()
			return c, nil
		}))
		_, e := Open(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "db.fixture", 3306, o)
		want := 1
		if bind {
			want = 3
		}
		if e == nil || calls != want {
			t.Fatal(bind, calls, e)
		}
		if !bind && !strings.Contains(e.Error(), "ssh-add") {
			t.Fatal("source hint absent", e)
		}
	}
	calls := 0
	o := quickOptions(StarterFunc(func(context.Context, sshplan.CommandSpec, io.Writer) (Process, error) {
		calls++
		return nil, errors.New("must not launch")
	}))
	if _, e := Open(context.Background(), sshplan.TunnelConfig{Host: "-oProxyCommand=bad", Port: 22}, "db.fixture", 3306, o); e == nil || calls != 0 {
		t.Fatal(calls, e)
	}
}
func TestWrongPortProofAndContextCancellation(t *testing.T) {
	child := &fixtureChild{done: make(chan struct{})}
	o := quickOptions(StarterFunc(func(_ context.Context, s sshplan.CommandSpec, w io.Writer) (Process, error) {
		p := forwardPort(t, s.Args)
		fmt.Fprintf(w, "debug1: Local forwarding listening on 127.0.0.1 port %d.\n", uint32(p)+1)
		return child, nil
	}))
	o.Dial = func(context.Context, uint16) error { t.Fatal("wrong port readiness accepted"); return nil }
	if _, e := Open(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "db.fixture", 3306, o); e == nil {
		t.Fatal("wrong-port proof accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Open(ctx, sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "db.fixture", 3306, o); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestOSStarterPrivateFixtureTunnel(t *testing.T) {
	if os.Getenv("OTTO_SSH_FIXTURE") == "1" {
		port := os.Getenv("OTTO_SSH_PORT")
		listener, e := net.Listen("tcp", "127.0.0.1:"+port)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(3)
		}
		fmt.Fprintf(os.Stderr, "debug1: Local forwarding listening on 127.0.0.1 port %s.\n", port)
		for {
			c, e := listener.Accept()
			if e != nil {
				os.Exit(0)
			}
			c.Close()
		}
	}
	// Reuse the real OS adapter with a test-binary fixture replacing only ssh's
	// executable. It owns the allocated listener, emits its own proof and is reaped.
	starter := StarterFunc(func(ctx context.Context, s sshplan.CommandSpec, w io.Writer) (Process, error) {
		p := forwardPort(t, s.Args)
		return (OSStarter{}).Start(ctx, sshplan.CommandSpec{Program: os.Args[0], Args: []string{"-test.run=^TestOSStarterPrivateFixtureTunnel$"}, Env: [][2]string{{"OTTO_SSH_FIXTURE", "1"}, {"OTTO_SSH_PORT", strconv.Itoa(int(p))}}}, w)
	})
	o := Options{Starter: starter, ReadyTimeout: 2 * time.Second, PollInterval: 5 * time.Millisecond}
	tunnel, e := Open(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "db.fixture", 3306, o)
	if e != nil {
		t.Fatal(e)
	}
	port := tunnel.LocalPort()
	if !tunnel.IsAlive() {
		t.Fatal("fixture died")
	}
	if e = tunnel.Close(); e != nil {
		t.Fatal(e)
	}
	conn, e := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port))), 50*time.Millisecond)
	if e == nil {
		conn.Close()
		t.Fatal("listener survived close")
	}
}
