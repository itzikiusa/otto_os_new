package apiclient

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// Source engine/tests.rs::invalid_proxy_is_a_send_error_not_a_direct_fallback:
// retain the builder error, actual send error, and default shared-client cases.
func TestAPISettingsProxyErrorsNeverFallBackDirect(t *testing.T) {
	repo := testRepo(t)
	e := newTestExecutor(t, repo, &memorySecrets{values: map[string]string{}})
	_, release, err := e.clientVia("w1", "alice", false, ExecuteRequest{}, "not a url")
	if release != nil {
		release()
	}
	if err == nil || !strings.Contains(err.Error(), "SSH tunnel") {
		t.Fatal(err)
	}
	_, err = e.sendRouted(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: "http://target.invalid"}, nil, false, false, "not a url")
	if err == nil || !strings.Contains(err.Error(), "SSH tunnel") {
		t.Fatal(err)
	}
	_, release, err = e.clientVia("w1", "alice", false, ExecuteRequest{}, "")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if len(e.clients) != 1 || len(e.settingsClients) != 0 {
		t.Fatal("default settings did not select shared cache")
	}
}
func TestAPISettingsCache32DistinctFromSharedClientsAndExpires(t *testing.T) {
	e := newTestExecutor(t, testRepo(t), &memorySecrets{values: map[string]string{}})
	for i := 0; i < 35; i++ {
		_, release, err := e.clientVia("w1", "alice", false, ExecuteRequest{}, fmt.Sprintf("socks5h://127.0.0.1:%d", 20000+i))
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	if len(e.settingsClients) != 32 || len(e.clients) != 1 {
		t.Fatal(len(e.settingsClients), len(e.clients))
	}
	for key, cached := range e.settingsClients {
		cached.used = time.Now().Add(-601 * time.Second)
		e.settingsClients[key] = cached
	}
	_, release, err := e.clientVia("w1", "alice", false, ExecuteRequest{}, "socks5h://127.0.0.1:22000")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if len(e.settingsClients) != 1 {
		t.Fatal("settings TTL not600s", len(e.settingsClients))
	}
}
func TestAPISocks5HResolvesTargetAtFarEndWithoutAllowLocal(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	observed := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		greeting := make([]byte, 2)
		if _, err = io.ReadFull(conn, greeting); err != nil {
			done <- err
			return
		}
		methods := make([]byte, int(greeting[1]))
		if _, err = io.ReadFull(conn, methods); err != nil {
			done <- err
			return
		}
		if _, err = conn.Write([]byte{5, 0}); err != nil {
			done <- err
			return
		}
		request := make([]byte, 5)
		if _, err = io.ReadFull(conn, request); err != nil {
			done <- err
			return
		}
		if request[0] != 5 || request[1] != 1 || request[3] != 3 {
			done <- fmt.Errorf("SOCKS domain request required: %v", request)
			return
		}
		domain := make([]byte, int(request[4])+2)
		if _, err = io.ReadFull(conn, domain); err != nil {
			done <- err
			return
		}
		observed <- string(domain[:len(domain)-2])
		if _, err = conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
			done <- err
			return
		}
		// Consume the real request headers without relying on target DNS/network.
		var header []byte
		one := make([]byte, 1)
		for !strings.HasSuffix(string(header), "\r\n\r\n") && len(header) < 16384 {
			if _, err = io.ReadFull(conn, one); err != nil {
				done <- err
				return
			}
			header = append(header, one[0])
		}
		_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 11\r\nConnection: close\r\n\r\nfar-end-ok!")
		done <- err
	}()
	e := newTestExecutor(t, testRepo(t), &memorySecrets{values: map[string]string{}})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	response, err := e.sendRouted(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: "http://only-at-bastion.invalid/path"}, nil, false, false, "socks5h://"+listener.Addr().String())
	if err != nil || response.Status != 200 || response.Body != "far-end-ok!" {
		t.Fatal(response, err)
	}
	labels := []string{}
	sshCount := 0
	for _, step := range response.Trace {
		labels = append(labels, step.Label)
		if step.Label == "SSH tunnel" {
			sshCount++
			if step.Detail != "routed via SOCKS5 over SSH" || step.Level != "info" || step.MS != nil {
				t.Errorf("SSH trace leaks route or changes source metadata: %#v", step)
			}
		}
	}
	if sshCount != 1 || strings.Join(labels, "|") != "Request|Sent request|SSH tunnel|Waiting (TTFB)|Downloaded|Completed" {
		t.Errorf("SSH timeline order/count: %v", labels)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if host := <-observed; host != "only-at-bastion.invalid" {
		t.Fatal("local DNS substituted target", host)
	}
}
