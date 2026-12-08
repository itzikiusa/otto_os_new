//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"otto/internal/mcp/valuejson"
	"otto/internal/redact"
	"strings"
	"sync"
	"time"
)

var transportPermits = make(chan struct{}, 64)

type liveSession struct {
	once      sync.Once
	nextID    int64
	process   *stdioSession
	http      *http.Client
	sse       *legacySSESession
	sessionID *string
	version   string
	permit    bool
}

func (s *liveSession) close() {
	s.once.Do(func() {
		if s.process != nil {
			s.process.close()
		}
		if s.sse != nil {
			s.sse.close()
		}
		if s.http != nil {
			s.http.CloseIdleConnections()
		}
		if s.permit {
			<-transportPermits
		}
	})
}

type stdioSession struct {
	command               *exec.Cmd
	input, output, stderr *os.File
	reader                *bufio.Reader
	waited, drained       chan struct{}
	once                  sync.Once
	tailMu                sync.Mutex
	tail                  []byte
	secrets               []string
}

func (p *stdioSession) close() {
	p.once.Do(func() {
		_ = p.command.Process.Kill()
		p.input.Close()
		p.output.Close()
		p.stderr.Close()
		<-p.waited
		<-p.drained
	})
}
func (p *stdioSession) annotate(err error) error {
	select {
	case <-p.drained:
	case <-time.After(250 * time.Millisecond):
	}
	p.tailMu.Lock()
	text := strings.TrimSpace(lossyClientUTF8(p.tail))
	p.tailMu.Unlock()
	if text == "" {
		return err
	}
	for _, secret := range p.secrets {
		text = strings.ReplaceAll(text, secret, "[redacted]")
	}
	text = redact.RedactText(text).Value
	text = strings.Join(strings.Fields(text), " ")
	return fmt.Errorf("%v; server stderr: %s", err, text)
}
func startStdio(transport Transport) (*stdioSession, error) {
	childIn, input, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	output, childOut, err := os.Pipe()
	if err != nil {
		childIn.Close()
		input.Close()
		return nil, err
	}
	stderr, childErr, err := os.Pipe()
	if err != nil {
		childIn.Close()
		input.Close()
		output.Close()
		childOut.Close()
		return nil, err
	}
	files := []*os.File{childIn, input, output, childOut, stderr, childErr}
	cleanup := func() {
		for _, file := range files {
			file.Close()
		}
	}
	command := exec.Command(transport.Command, transport.Args...)
	env := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if IsStdioBaseEnv(key) {
			env[key] = value
		}
	}
	for key, value := range transport.Env {
		env[key] = value
	}
	for key, value := range env {
		command.Env = append(command.Env, key+"="+value)
	}
	if command.Env == nil {
		command.Env = []string{}
	}
	command.Stdin = childIn
	command.Stdout = childOut
	command.Stderr = childErr
	if err := command.Start(); err != nil {
		cleanup()
		return nil, fmt.Errorf("spawn '%s': %w", transport.Command, err)
	}
	childIn.Close()
	childOut.Close()
	childErr.Close()
	p := &stdioSession{command: command, input: input, output: output, stderr: stderr, reader: bufio.NewReader(output), waited: make(chan struct{}), drained: make(chan struct{})}
	for _, value := range transport.Env {
		if len(value) >= 4 {
			p.secrets = append(p.secrets, value)
		}
	}
	go func() { _ = command.Wait(); close(p.waited) }()
	go func() {
		defer close(p.drained)
		buffer := make([]byte, 1024)
		for {
			n, err := stderr.Read(buffer)
			if n > 0 {
				p.tailMu.Lock()
				p.tail = append(p.tail, buffer[:n]...)
				if len(p.tail) > 4096 {
					p.tail = append([]byte(nil), p.tail[len(p.tail)-4096:]...)
				}
				p.tailMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	return p, nil
}
func initRequest() map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": int64(1), "method": "initialize", "params": map[string]any{"protocolVersion": clientProtocolVersion, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "otto-control-plane", "version": "0.2.0"}}}
}
func httpSend(ctx context.Context, client *http.Client, transport Transport, body any, session *string, version string) (*http.Response, error) {
	raw, err := valuejson.Marshal(body)
	if err != nil {
		return nil, err
	}
	parsed, err := parseClientURL(transport.URL)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, "POST", parsed.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	for key, value := range transport.Headers {
		request.Header.Add(key, value)
	}
	if session != nil {
		request.Header.Add("Mcp-Session-Id", *session)
	}
	if version != "" {
		request.Header.Add("MCP-Protocol-Version", version)
	}
	return client.Do(request)
}

// net/http and URL validation errors may contain private endpoints or query
// values. Preserve cancellation classes without returning those causes.
func publicHTTPConnectionError(stage string, err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %w", stage, context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %w", stage, context.DeadlineExceeded)
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return fmt.Errorf("%s: connection timed out", stage)
	}
	return fmt.Errorf("%s: connection failed", stage)
}

func (c *Client) open(parent context.Context) (*liveSession, error) {
	ctx, cancel := context.WithTimeout(parent, OperationTimeout)
	defer cancel()
	select {
	case transportPermits <- struct{}{}:
	case <-ctx.Done():
		return nil, errors.New("MCP transport budget busy; try again")
	}
	live := &liveSession{nextID: 2, permit: true}
	success := false
	defer func() {
		if !success {
			live.close()
		}
	}()
	switch c.transport.Kind {
	case "stdio":
		process, err := startStdio(c.transport)
		if err != nil {
			return nil, err
		}
		live.process = process
		stop := context.AfterFunc(ctx, process.close)
		defer stop()
		if err = writeLine(process.input, initRequest()); err != nil {
			return nil, process.annotate(err)
		}
		result, err := readUntilID(process.reader, process.input, 1)
		if err != nil {
			return nil, process.annotate(err)
		}
		if _, err = validateInitializeResult(result); err != nil {
			return nil, process.annotate(err)
		}
		if err = writeLine(process.input, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
			return nil, process.annotate(err)
		}
	case "sse":
		client, err := httpClientFor(ctx, c.transport.URL, c.transport.Guard)
		if err != nil {
			return nil, errors.New("invalid or disallowed MCP SSE URL")
		}
		live.http = client
		live.sse, err = openLegacySSE(ctx, c.ctx, client, c.transport)
		if err != nil {
			return nil, err
		}
	case "http":
		client, err := httpClientFor(ctx, c.transport.URL, c.transport.Guard)
		if err != nil {
			return nil, publicHTTPConnectionError("MCP HTTP setup", err)
		}
		live.http = client
		response, err := httpSend(ctx, client, c.transport, initRequest(), nil, "")
		if err != nil {
			return nil, publicHTTPConnectionError("MCP HTTP initialize", err)
		}
		if values := response.Header.Values("Mcp-Session-Id"); len(values) > 0 {
			value := values[0]
			live.sessionID = &value
		}
		message, err := parseHTTPMessage(response, 1, nil)
		if err != nil {
			return nil, err
		}
		id, ok := numericID(message["id"])
		_, method := message["method"]
		if message["jsonrpc"] != "2.0" || !ok || id != 1 || method {
			return nil, errors.New("invalid initialize response envelope")
		}
		if failure, present := message["error"]; present {
			return nil, fmt.Errorf("initialize: %w", httpRPCError(failure))
		}
		result, present := message["result"]
		if !present {
			return nil, errors.New("initialize response missing result")
		}
		live.version, err = validateInitializeResult(result)
		if err != nil {
			return nil, err
		}
		if response, err = httpSend(ctx, client, c.transport, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, live.sessionID, live.version); err == nil {
			response.Body.Close()
		}
	default:
		return nil, errors.New("unsupported MCP transport")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	success = true
	return live, nil
}
func (s *liveSession) run(parent context.Context, transport Transport, request map[string]any) (any, bool, error) {
	ctx, cancel := context.WithTimeout(parent, OperationTimeout)
	defer cancel()
	id := s.nextID
	s.nextID++
	body := map[string]any{"jsonrpc": "2.0", "id": id}
	for _, key := range []string{"method", "params"} {
		if value, present := request[key]; present {
			body[key] = value
		}
	}
	if s.process != nil {
		p := s.process
		select {
		case <-p.waited:
			return nil, true, p.annotate(errors.New("server process exited"))
		default:
		}
		stop := context.AfterFunc(ctx, p.close)
		defer stop()
		if err := writeLine(p.input, body); err != nil {
			return nil, true, p.annotate(err)
		}
		result, err := readUntilID(p.reader, p.input, id)
		if err != nil {
			return nil, false, p.annotate(err)
		}
		return result, false, nil
	}
	if s.sse != nil {
		message, notDelivered, err := s.sse.request(ctx, body, id)
		if err != nil {
			return nil, notDelivered, err
		}
		if result, present := message["result"]; present {
			return result, false, nil
		}
		return nil, false, errors.New("MCP SSE server returned a JSON-RPC error")
	}
	// An approved redirect means a peer already responded to the original
	// POST. Later dial or session errors cannot establish nondelivery.
	client := *s.http
	redirected := false
	if check := client.CheckRedirect; check != nil {
		client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
			redirected = true
			return check(request, via)
		}
	}
	response, err := httpSend(ctx, &client, transport, body, s.sessionID, s.version)
	if err != nil {
		var op *net.OpError
		notDelivered := !redirected && errors.As(err, &op) && op.Op == "dial"
		return nil, notDelivered, publicHTTPConnectionError("MCP HTTP request", err)
	}
	if response.StatusCode == 404 && s.sessionID != nil {
		response.Body.Close()
		return nil, !redirected, errors.New("mcp session expired")
	}
	answer := func(reply map[string]any) {
		go func() {
			if response, err := httpSend(ctx, s.http, transport, reply, s.sessionID, s.version); err == nil {
				response.Body.Close()
			}
		}()
	}
	message, err := parseHTTPMessage(response, id, answer)
	if err != nil {
		return nil, false, err
	}
	if result, present := message["result"]; present {
		return result, false, nil
	}
	if failure, present := message["error"]; present {
		return nil, false, httpRPCError(failure)
	}
	return nil, false, errors.New("no result in response")
}
