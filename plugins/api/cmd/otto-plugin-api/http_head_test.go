package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestHTTPHeadWorkerHelper(t *testing.T) {
	if os.Getenv("OTTO_API_HEAD_TEST_HELPER") != "1" {
		return
	}
	os.Args = []string{os.Args[0], "--api-head"}
	main()
	os.Exit(0)
}

func TestHTTPHeadWorkerDoesOnePinnedRequest(t *testing.T) {
	mock, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	events := make(chan string, 1)
	go func() {
		c, err := mock.Accept()
		if err != nil {
			events <- err.Error()
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		req, err := http.ReadRequest(bufio.NewReader(c))
		if err != nil {
			events <- err.Error()
			return
		}
		events <- req.Method + " " + req.URL.RequestURI() + " / " + req.Header.Get("X-Fixture")
		_, _ = fmt.Fprint(c, "HTTP/1.1 302 Found\r\nX-First: a\r\nLocation: https://example.invalid/blocked\r\nX-First: b\r\nContent-Length: 999999999\r\n\r\n")
	}()

	child := exec.Command(os.Args[0], "-test.run=^TestHTTPHeadWorkerHelper$")
	child.Env = append(os.Environ(), "OTTO_API_HEAD_TEST_HELPER=1")
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = child.Wait()
	})
	encoder, decoder := json.NewEncoder(in), json.NewDecoder(out)
	var capability struct {
		ID     int `json:"id"`
		Output struct {
			Protocol int `json:"protocol"`
		} `json:"output"`
	}
	if err := encoder.Encode(map[string]any{"version": 1, "id": 1, "operation": "capability"}); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&capability); err != nil || capability.ID != 1 || capability.Output.Protocol != 1 {
		t.Fatalf("missing HEAD capability: %+v, %v", capability, err)
	}
	address := mock.Addr().String()
	var reply struct {
		ID     int `json:"id"`
		Output struct {
			Status  int `json:"status"`
			Headers []struct {
				Key   string `json:"key"`
				Value []byte `json:"value"`
			} `json:"headers"`
		} `json:"output"`
	}
	frame := map[string]any{
		"version": 1, "id": 2, "operation": "head", "timeout_ms": 1000,
		"url": "http://" + address + "/a%20b?x=a%2Fb", "address": address,
		"headers": []map[string]string{{"key": "x-fixture", "value": "ok"}},
	}
	if err := encoder.Encode(frame); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if reply.ID != 2 || reply.Output.Status != http.StatusFound || len(reply.Output.Headers) != 4 {
		t.Fatalf("bad HEAD reply: %+v", reply)
	}
	if got := <-events; got != "HEAD /a%20b?x=a%2Fb / ok" {
		t.Fatalf("request changed: %q", got)
	}
	if reply.Output.Headers[0].Key != "x-first" || string(reply.Output.Headers[2].Value) != "b" {
		t.Fatalf("response header order changed: %+v", reply.Output.Headers)
	}
}
