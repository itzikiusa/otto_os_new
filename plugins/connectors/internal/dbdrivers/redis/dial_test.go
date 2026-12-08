package redis

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"syscall"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
)

func TestDialRefusalMatchesNativeError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test matches the host's POSIX refused-connect display")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: port}
	conn, err := dialWire(context.Background(), cfg)
	if conn != nil {
		conn.Close()
		t.Fatal("unexpected listener on the closed fixture port")
	}
	want := fmt.Sprintf("Connection refused (os error %d)", syscall.ECONNREFUSED)
	if err == nil || err.Error() != want {
		t.Fatalf("want exact native refusal %q, got %v", want, err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := dialWire(cancelled, cfg); !errors.Is(err, context.Canceled) {
		t.Fatalf("dial cancellation changed: %v", err)
	}
}
