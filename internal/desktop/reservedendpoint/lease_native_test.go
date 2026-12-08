//go:build darwin || linux

package reservedendpoint

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// These actual OS controls are root-only. They inherit descriptors into this
// exact test executable, never an installed daemon or a user data profile.
func requireEndpointOS(t *testing.T) {
	t.Helper()
	if os.Getenv("OTTO_TEST_RESERVED_ENDPOINT_OS") != "1" {
		t.Skip("root-only original-child inherited endpoint controls")
	}
}

type endpointRequest struct {
	Origin, Nonce string
	Accept        bool
}
type endpointReply struct {
	Ready, Accepted bool
	Origin, Error   string
}

func TestReservedEndpointInheritedChild(t *testing.T) {
	if os.Getenv("OTTO_RESERVED_ENDPOINT_CHILD") != "1" {
		return
	}
	// FD3 and FD4 remain the original existing native control slots. Endpoint
	// adoption must consume only FD5 and leave this real protocol functioning.
	if err := syscall.SetNonblock(3, true); err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetNonblock(4, true); err != nil {
		t.Fatal(err)
	}
	control := os.NewFile(3, "private original control")
	ready := os.NewFile(4, "private original readiness")
	defer control.Close()
	defer ready.Close()
	var req endpointRequest
	if err := json.NewDecoder(io.LimitReader(control, 65536)).Decode(&req); err != nil {
		t.Fatal(err)
	}
	listener, err := AdoptInherited(req.Origin)
	if err != nil {
		if e := json.NewEncoder(ready).Encode(endpointReply{Error: err.Error()}); e != nil {
			t.Fatal(e)
		}
		return
	}
	defer listener.Close()
	stopped := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, control); _ = listener.Close(); close(stopped) }()
	var reply endpointReply
	reply.Origin = "http://" + listener.Addr().String()
	if reply.Origin != req.Origin {
		reply.Error = "adopted endpoint differs from captured origin"
	} else if req.Accept {
		conn, e := listener.Accept()
		if e != nil {
			reply.Error = e.Error()
		} else {
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			line, e := bufio.NewReader(io.LimitReader(conn, 1024)).ReadString('\n')
			if e != nil || line != req.Nonce+"\n" {
				reply.Error = fmt.Sprintf("original queued connection lost: %q %v", line, e)
			} else {
				_, e = io.WriteString(conn, "accepted:"+req.Nonce+"\n")
				reply.Accepted = e == nil
				if e != nil {
					reply.Error = e.Error()
				}
			}
			_ = conn.Close()
		}
	}
	reply.Ready = reply.Error == "" && (!req.Accept || reply.Accepted)
	if err := json.NewEncoder(ready).Encode(reply); err != nil {
		t.Error(err)
	}
	<-stopped // Parent control EOF closes the exact adopted listener before exit.
}

type endpointChild struct {
	cmd            *exec.Cmd
	control, ready *os.File
	done           chan struct{}
	waitErr        error
	readerDone     chan struct{}
	once           sync.Once
}

func startEndpointChild(t *testing.T, file *os.File, req endpointRequest) *endpointChild {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	configR, configW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	readyR, readyW, err := os.Pipe()
	if err != nil {
		configR.Close()
		configW.Close()
		t.Fatal(err)
	}
	child := &endpointChild{control: configW, ready: readyR, done: make(chan struct{})}
	child.cmd = exec.Command(executable, "-test.run=^TestReservedEndpointInheritedChild$", "-test.count=1")
	child.cmd.Env = []string{"OTTO_RESERVED_ENDPOINT_CHILD=1"}
	child.cmd.Stdout = io.Discard
	child.cmd.Stderr = io.Discard
	child.cmd.ExtraFiles = []*os.File{configR, readyW, file} // exact FD3,FD4,FD5
	err = child.cmd.Start()
	_ = configR.Close()
	_ = readyW.Close()
	if err != nil {
		configW.Close()
		readyR.Close()
		t.Fatal(err)
	}
	go func() { child.waitErr = child.cmd.Wait(); close(child.done) }() // sole original Wait
	t.Cleanup(func() { child.close(t) })
	if err = json.NewEncoder(configW).Encode(req); err != nil {
		t.Fatal(err)
	}
	return child
}
func (c *endpointChild) reply(t *testing.T) endpointReply {
	t.Helper()
	var result endpointReply
	got := make(chan error, 1)
	c.readerDone = make(chan struct{})
	go func() {
		defer close(c.readerDone)
		got <- json.NewDecoder(io.LimitReader(c.ready, 65536)).Decode(&result)
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal("actual child readiness frame", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("actual inherited child did not finish readiness")
	}
	return result
}
func (c *endpointChild) close(t *testing.T) {
	t.Helper()
	c.once.Do(func() {
		_ = c.control.Close()
		_ = c.ready.Close()
		select {
		case <-c.done:
		case <-time.After(3 * time.Second):
			// This exact fixture starts no descendants. Only the original os.Process
			// handle may receive cancellation; a timeout never permits abandoning Wait.
			if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			<-c.done
		}
		if c.readerDone != nil {
			<-c.readerDone
		}
		if c.waitErr != nil {
			t.Error("original self-child did not exit cleanly", c.waitErr)
		}
	})
}
func originalListener(t *testing.T, address string) *net.TCPListener {
	t.Helper()
	value, err := net.ResolveTCPAddr("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", value)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}
func queuedConnection(t *testing.T, address, nonce string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", address, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = io.WriteString(conn, nonce+"\n"); err != nil {
		t.Fatal(err)
	}
	return conn
}
func assertAcceptedOriginal(t *testing.T, file *os.File, origin string, conn net.Conn, nonce string) {
	t.Helper()
	child := startEndpointChild(t, file, endpointRequest{Origin: origin, Nonce: nonce, Accept: true})
	// exec has acquired its duplicate; only the original reservation remains in
	// this parent. Do not let a forgotten transfer duplicate mask lease loss.
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	reply := child.reply(t)
	if !reply.Ready || !reply.Accepted || reply.Origin != origin || reply.Error != "" {
		t.Fatalf("original inherited socket did not become ready: %+v", reply)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || line != "accepted:"+nonce+"\n" {
		t.Fatalf("child did not accept prequeued ORIGINAL socket: %q %v", line, err)
	}
	child.close(t)
}
func TestInheritedFD5AcceptsAlreadyQueuedOriginalSocketBeforeReady(t *testing.T) {
	requireEndpointOS(t)
	listener := originalListener(t, "127.0.0.1:0")
	origin := "http://" + listener.Addr().String()
	nonce := "queued-before-child-acquisition"
	conn := queuedConnection(t, listener.Addr().String(), nonce)
	file, err := listener.File()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	assertAcceptedOriginal(t, file, origin, conn, nonce)
	// Parent's ORIGINAL listener remains owned and bound after child has joined.
	other, err := net.Listen("tcp4", listener.Addr().String())
	if err == nil {
		other.Close()
		t.Fatal("parent reservation was released during inherited handoff")
	}
}
func TestLeaseCapturesOriginalOriginAndKeepsConfiguredAddress(t *testing.T) {
	requireEndpointOS(t)
	lease, err := Reserve(context.Background(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	origin := lease.Origin()
	address := strings.TrimPrefix(origin, "http://")
	if address == origin || !strings.HasPrefix(address, "127.0.0.1:") || strings.HasSuffix(address, ":0") {
		t.Fatal("origin not actual reserved endpoint", origin)
	}
	if second, err := Reserve(context.Background(), address); err == nil {
		second.Close()
		t.Fatal("occupied configured endpoint silently substituted another port")
	}
	file, err := lease.Duplicate()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	conn := queuedConnection(t, address, "lease-original-accept")
	assertAcceptedOriginal(t, file, origin, conn, "lease-original-accept")
	if lease.Origin() != origin {
		t.Fatal("captured endpoint changed")
	}
	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Reserve(context.Background(), address)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Origin() != origin {
		t.Fatal("same configured restart address changed", again.Origin(), origin)
	}
	if err := lease.Close(); err != nil {
		t.Fatal("repeated Close not idempotent", err)
	}
	if duplicate, err := lease.Duplicate(); err == nil {
		duplicate.Close()
		t.Fatal("closed original lease created a replacement")
	}
}
func TestFD5RejectsSubstitutedSocketAndLeavesOriginalReservation(t *testing.T) {
	requireEndpointOS(t)
	original := originalListener(t, "127.0.0.1:0")
	substitute := originalListener(t, "127.0.0.1:0")
	file, err := substitute.File()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	child := startEndpointChild(t, file, endpointRequest{Origin: "http://" + original.Addr().String()})
	reply := child.reply(t)
	if reply.Ready || reply.Error == "" {
		t.Fatal("substitute inherited socket accepted", reply)
	}
	child.close(t)
	fresh, err := net.Listen("tcp4", original.Addr().String())
	if err == nil {
		fresh.Close()
		t.Fatal("original reservation lost after substitution rejection")
	}
}
func TestFD5RejectsRegularUDPNonLoopbackAndMismatchedOrigin(t *testing.T) {
	requireEndpointOS(t)
	for _, kind := range []string{"regular", "udp", "connected-stream", "non-loopback", "mismatched-origin"} {
		t.Run(kind, func(t *testing.T) {
			var file *os.File
			origin := "http://127.0.0.1:43777"
			switch kind {
			case "regular":
				var err error
				file, err = os.Create(filepath.Join(t.TempDir(), "not-a-socket"))
				if err != nil {
					t.Fatal(err)
				}
			case "udp":
				packet, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
				if err != nil {
					t.Fatal(err)
				}
				defer packet.Close()
				file, err = packet.File()
				if err != nil {
					t.Fatal(err)
				}
			case "connected-stream":
				listener := originalListener(t, "127.0.0.1:0")
				conn, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				file, err = conn.File()
				if err != nil {
					t.Fatal(err)
				}
				origin = "http://" + conn.LocalAddr().String()
			case "non-loopback":
				listener := originalListener(t, "0.0.0.0:0")
				var err error
				file, err = listener.File()
				if err != nil {
					t.Fatal(err)
				}
				origin = "http://127.0.0.1:" + fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
			case "mismatched-origin":
				listener := originalListener(t, "127.0.0.1:0")
				var err error
				file, err = listener.File()
				if err != nil {
					t.Fatal(err)
				}
				origin = "http://127.0.0.1:" + fmt.Sprint(1+listener.Addr().(*net.TCPAddr).Port%65535)
			}
			defer file.Close()
			child := startEndpointChild(t, file, endpointRequest{Origin: origin})
			reply := child.reply(t)
			if reply.Ready || reply.Error == "" {
				t.Fatal("invalid inherited endpoint advertised Ready", kind, reply)
			}
			child.close(t)
		})
	}
}
func TestReserveCancellationAndInvalidAddressRemainInert(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if lease, err := Reserve(ctx, "127.0.0.1:0"); !errors.Is(err, context.Canceled) || lease != nil {
		if lease != nil {
			lease.Close()
		}
		t.Fatal("canceled reserve was not inert", err)
	}
	for _, address := range []string{"0.0.0.0:0", "192.0.2.1:0", "localhost:0", "127.0.0.1", "127.0.0.1:65536"} {
		if lease, err := Reserve(context.Background(), address); err == nil || lease != nil {
			if lease != nil {
				lease.Close()
			}
			t.Fatal("invalid/nonloopback reservation accepted", address, err)
		}
	}
}
