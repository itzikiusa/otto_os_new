package daemon

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Reflection allows this test to run against the original BootOptions rather
// than failing compilation before it demonstrates the actual rebind bug.
func setOwnedListenerIfSupported(options *BootOptions, listener net.Listener) bool {
	field := reflect.ValueOf(options).Elem().FieldByName("OwnedListener")
	if !field.IsValid() || !field.CanSet() {
		return false
	}
	value := reflect.ValueOf(listener)
	if !value.Type().AssignableTo(field.Type()) {
		return false
	}
	field.Set(value)
	return true
}

func TestOwnedListenerActualDaemonUsesOriginalReservedSocket(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	cfg := testConfig(t)
	cfg.Port = uint16(listener.Addr().(*net.TCPAddr).Port)
	options := privateFixtureBootOptions(t)
	supported := setOwnedListenerIfSupported(&options, listener)
	server, err := NewWithOptions(cfg, options)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx) }()
	joined := false
	t.Cleanup(func() {
		cancel()
		if !joined {
			<-done
		}
	})
	select {
	case <-server.Ready():
	case err := <-done:
		joined = true
		t.Fatalf("normal daemon tried to rebind instead of consuming original reserved socket (option supported=%t): %v", supported, err)
	case <-time.After(10 * time.Second):
		t.Fatal("normal daemon never made its original socket ready")
	}
	if server.Address() != listener.Addr().String() {
		t.Fatal("normal daemon substituted a different endpoint")
	}
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + server.Address() + "/api/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal("original socket does not serve actual normal daemon", response.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		joined = true
		t.Fatal(err)
	}
	joined = true
}

func TestOwnedListenerMismatchedOriginFailsBeforeProfileMutation(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(t.TempDir(), "must-not-create-profile")
	cfg.Port = 0 // Explicit inherited socket MUST have a concrete exact origin.
	options := privateFixtureBootOptions(t)
	if !setOwnedListenerIfSupported(&options, listener) {
		t.Fatal("normal daemon has no original-listener admission boundary")
	}
	server, err := NewWithOptions(cfg, options)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err = server.Run(ctx)
	}
	if err == nil {
		t.Fatal("zero/mismatched inherited origin admitted")
	}
	if _, statErr := os.Lstat(cfg.DataDir); !os.IsNotExist(statErr) {
		t.Fatal("invalid inherited origin mutated selected profile", statErr)
	}
}

func TestOwnedListenerClosedOriginalFailsBeforeProfileMutation(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t)
	cfg.DataDir = filepath.Join(t.TempDir(), "must-not-create-profile")
	cfg.Port = uint16(port)
	options := privateFixtureBootOptions(t)
	if !setOwnedListenerIfSupported(&options, listener) {
		t.Fatal("normal daemon has no original-listener admission boundary")
	}
	server, err := NewWithOptions(cfg, options)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err = server.Run(ctx)
	}
	if err == nil {
		t.Fatal("closed original socket admitted")
	}
	if _, statErr := os.Lstat(cfg.DataDir); !os.IsNotExist(statErr) {
		t.Fatal("closed original socket mutated profile", statErr)
	}
}
