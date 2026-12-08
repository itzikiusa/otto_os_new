package main

import (
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestKafkaDriverExitsPromptlyOnStdinEOFDuringStalledHandshake(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan struct{})
	var acceptOnce sync.Once
	var mu sync.Mutex
	closing := false
	var held []net.Conn
	var acceptWG sync.WaitGroup
	acceptWG.Add(1)
	go func() {
		defer acceptWG.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if closing {
				mu.Unlock()
				c.Close()
				return
			}
			held = append(held, c)
			mu.Unlock()
			acceptOnce.Do(func() { close(accepted) })
		}
	}()
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		closing = true
		for _, c := range held {
			c.Close()
		}
		mu.Unlock()
		acceptWG.Wait()
	})

	pr, pw := io.Pipe()
	driverErr := make(chan error, 1)
	go func() {
		driverErr <- serveKafkaDriver(pr, io.Discard)
	}()

	cfg := fmt.Sprintf(
		`{"version":1,"id":1,"operation":"configure","config":{"bootstrap_servers":%q,"security_protocol":"plaintext"},"want_capabilities":true}`+"\n",
		ln.Addr().String(),
	)
	if _, err := io.WriteString(pw, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(pw, `{"version":1,"id":2,"operation":"evaluate_lag_alerts","groups":["lag-fixture-a"]}`+"\n"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not open broker socket for evaluate_lag_alerts")
	}

	// Closing stdin while cxn.init() is blocked in ApiVersions readResponse(nil, ...)
	// must close the KafkaClient before jobs.Wait() so shutdown does not stall for
	// kafkaSocketConn's 10s read deadline.
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-driverErr:
		if err != nil {
			t.Fatalf("serveKafkaDriver returned error on clean EOF: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serveKafkaDriver hung > 2s after stdin EOF during stalled ApiVersions handshake")
	}
}
