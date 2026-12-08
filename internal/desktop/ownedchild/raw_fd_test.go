package ownedchild

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A real private pipe, no child/process/native constructor. Dup+Fd deliberately
// reproduce os/exec ExtraFiles' blocking descriptor transfer without using FD3/4
// or mutating any other test's descriptors.
type rawControlWitness struct {
	control interface {
		Read([]byte) (int, error)
		Write([]byte) (int, error)
		Close() error
	}
	once    sync.Once
	entered chan struct{}
}

func (w *rawControlWitness) Read(b []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	return w.control.Read(b)
}
func (w *rawControlWitness) Write(b []byte) (int, error) { return w.control.Write(b) }
func (w *rawControlWitness) Close() error                { return w.control.Close() }
func witnessBlocked() bool {
	// Read only this test process's stack-state labels, never print stack content.
	data := make([]byte, 1<<20)
	n := runtime.Stack(data, true)
	for _, section := range strings.Split(string(data[:n]), "\n\n") {
		if strings.Contains(section, "(*rawControlWitness).Read") && (strings.Contains(strings.SplitN(section, "\n", 2)[0], "[syscall") || strings.Contains(strings.SplitN(section, "\n", 2)[0], "[IO wait")) {
			return true
		}
	}
	return false
}
func TestRawInheritedPrivatePipeReadInterruptedAndJoinedOnServerReturn(t *testing.T) {
	configR, configW, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer configW.Close()
	readyR, readyW, e := os.Pipe()
	if e != nil {
		_ = configR.Close()
		t.Fatal(e)
	}
	defer readyR.Close()
	rawR, e := syscall.Dup(int(configR.Fd()))
	_ = configR.Close()
	if e != nil {
		_ = readyW.Close()
		t.Fatal(e)
	}
	rawW, e := syscall.Dup(int(readyW.Fd()))
	_ = readyW.Close()
	if e != nil {
		_ = syscall.Close(rawR)
		t.Fatal(e)
	}
	control, e := adoptInherited(rawR, rawW)
	if e != nil {
		_ = syscall.Close(rawR)
		_ = syscall.Close(rawW)
		t.Fatal(e)
	}
	witness := &rawControlWitness{control: control, entered: make(chan struct{})}
	defer witness.Close()
	done := make(chan error, 1)
	bodyReturned := make(chan struct{})
	go func() {
		done <- Serve(context.Background(), witness, func(ctx context.Context, _ Start, send func(string) error) error {
			if e := send("127.0.0.1:42002"); e != nil {
				return e
			}
			deadline := time.Now().Add(time.Second)
			for !witnessBlocked() {
				if time.Now().After(deadline) {
					t.Error("private raw EOF reader did not enter blocking operation")
					break
				}
				runtime.Gosched()
			}
			close(bodyReturned)
			return nil
		})
	}()
	if e = WriteStart(configW, validStart()); e != nil {
		t.Fatal(e)
	}
	if _, e = ReadReady(readyR); e != nil {
		t.Fatal(e)
	}
	<-bodyReturned
	joined := false
	select {
	case e = <-done:
		joined = true
	case <-time.After(250 * time.Millisecond):
		t.Error("real inherited raw-pipe EOF reader survived server return/Close; join blocked")
	}
	// Always release the original parent's write end before leaving even on RED,
	// then join. This test cannot strand an OS read or goroutine after failure.
	_ = configW.Close()
	if !joined {
		select {
		case e = <-done:
		case <-time.After(time.Second):
			t.Fatal("private regression cleanup failed to join after parentEOF")
		}
	}
	if e != nil {
		t.Fatal(e)
	}
}
