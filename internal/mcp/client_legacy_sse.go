//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/mcp/valuejson"
)

const legacySSEStreamLifetime = 24 * time.Hour

var errLegacySSEClosed = errors.New("MCP SSE event stream closed")

type legacySSEWaiter struct {
	id    int64
	reply chan map[string]any
}

type legacySSESession struct {
	ctx        context.Context
	cancel     context.CancelFunc
	client     *http.Client
	endpoint   *url.URL
	headers    map[string]string
	readerDone chan struct{}
	writerDone chan struct{}

	// Each client slot has one operation in flight. The stream reader matches
	// its response by ID and handles server requests independently.
	mu     sync.Mutex
	waiter *legacySSEWaiter
}

func openLegacySSE(ctx, lifetime context.Context, client *http.Client, transport Transport) (*legacySSESession, error) {
	base, err := parseClientURL(transport.URL)
	if err != nil {
		return nil, errors.New("invalid MCP SSE URL")
	}
	stream, cancel := context.WithTimeout(lifetime, legacySSEStreamLifetime)
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	started := false
	defer func() {
		if !started {
			cancel()
		}
	}()
	request, err := http.NewRequestWithContext(stream, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, errors.New("invalid MCP SSE stream request")
	}
	request.Header.Set("Accept", "text/event-stream")
	for key, value := range transport.Headers {
		request.Header.Add(key, value)
	}
	// Startup is bounded by ctx. A healthy stream survives that request's
	// cancellation and later closes with the pooled client or its own limit.
	streamClient := *client
	streamClient.Timeout = 0
	response, err := streamClient.Do(request)
	if err != nil {
		return nil, errors.New("could not open MCP SSE event stream")
	}
	defer func() {
		if !started {
			response.Body.Close()
		}
	}()
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode < 200 || response.StatusCode >= 300 || mediaType != "text/event-stream" {
		return nil, fmt.Errorf("MCP SSE event stream refused (HTTP %d)", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), MaxBodyBytes+1)
	for {
		name, data, err := nextLegacySSEEvent(scanner)
		if err != nil {
			return nil, errors.New("MCP SSE stream did not name a valid endpoint")
		}
		if name != "endpoint" {
			continue
		}
		ref, err := whatwg.ParseRef(base.String(), strings.TrimSpace(data))
		if err != nil || strings.TrimSpace(data) == "" {
			return nil, errors.New("invalid MCP SSE endpoint event")
		}
		endpoint, err := url.Parse(ref.Href(false))
		if err != nil || endpoint.User != nil || !sameHTTPOrigin(base, endpoint) {
			return nil, errors.New("MCP SSE endpoint is outside the configured origin")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s := &legacySSESession{ctx: stream, cancel: cancel, client: client, endpoint: endpoint, headers: transport.Headers,
			readerDone: make(chan struct{}), writerDone: make(chan struct{})}
		answers := make(chan map[string]any, 8)
		go s.replyToServer(answers)
		go s.readStream(scanner, response.Body, answers)
		started = true
		message, _, err := s.request(ctx, initRequest(), 1)
		if err != nil {
			s.close()
			return nil, err
		}
		if _, err = validateInitializeResult(message["result"]); err != nil {
			s.close()
			return nil, errors.New("invalid MCP SSE initialize response")
		}
		_ = s.post(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
		return s, nil
	}
}

func nextLegacySSEEvent(scanner *bufio.Scanner) (name, data string, err error) {
	var payload strings.Builder
	lines := 0
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if lines != 0 {
				return name, payload.String(), nil
			}
			name = ""
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			name = value
		case "data":
			if lines > 0 {
				payload.WriteByte('\n')
			}
			if payload.Len()+len(value) > MaxBodyBytes {
				return "", "", errors.New("MCP SSE event exceeded size cap")
			}
			payload.WriteString(value)
			lines++
		}
	}
	return "", "", errLegacySSEClosed
}

func (s *legacySSESession) readStream(scanner *bufio.Scanner, body io.ReadCloser, answers chan<- map[string]any) {
	defer close(s.readerDone)
	defer body.Close()
	defer s.cancel()
	for {
		name, data, err := nextLegacySSEEvent(scanner)
		if err != nil {
			return
		}
		if name == "endpoint" {
			continue
		}
		message, err := decodeClientJSON([]byte(data))
		if err != nil || clientObject(message)["jsonrpc"] != "2.0" {
			continue
		}
		if answer := serverRequestAnswer(message); answer != nil {
			select {
			case answers <- answer:
			default:
				// Bound unsolicited requests without delaying tool responses.
				return
			}
			continue
		}
		if !isResponse(message) {
			continue
		}
		value := clientObject(message)
		id, ok := numericID(value["id"])
		s.mu.Lock()
		if ok && s.waiter != nil && s.waiter.id == id {
			s.waiter.reply <- value
			s.waiter = nil
		}
		s.mu.Unlock()
	}
}

func (s *legacySSESession) replyToServer(answers <-chan map[string]any) {
	defer close(s.writerDone)
	for s.ctx.Err() == nil {
		select {
		case <-s.ctx.Done():
			return
		case answer := <-answers:
			ctx, cancel := context.WithTimeout(s.ctx, OperationTimeout)
			_ = s.post(ctx, answer)
			cancel()
		}
	}
}

func (s *legacySSESession) post(ctx context.Context, body any) error {
	raw, err := valuejson.Marshal(body)
	if err != nil {
		return errors.New("could not encode MCP SSE message")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint.String(), bytes.NewReader(raw))
	if err != nil {
		return errors.New("invalid MCP SSE message request")
	}
	request.Header.Set("Content-Type", "application/json")
	for key, value := range s.headers {
		request.Header.Add(key, value)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return errors.New("MCP SSE message delivery failed")
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("MCP SSE message refused (HTTP %d)", response.StatusCode)
	}
	return nil
}

func (s *legacySSESession) request(ctx context.Context, body any, id int64) (map[string]any, bool, error) {
	if s.ctx.Err() != nil {
		return nil, true, errLegacySSEClosed
	}
	waiter := &legacySSEWaiter{id: id, reply: make(chan map[string]any, 1)}
	s.mu.Lock()
	s.waiter = waiter
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.waiter = nil
		s.mu.Unlock()
	}()
	if err := s.post(ctx, body); err != nil {
		// A reply failure cannot establish whether the provider ran the tool.
		return nil, false, err
	}
	select {
	case message := <-waiter.reply:
		return message, false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case <-s.readerDone:
		select {
		case message := <-waiter.reply:
			return message, false, nil
		default:
			return nil, false, errLegacySSEClosed
		}
	}
}

func (s *legacySSESession) close() {
	s.cancel()
	<-s.readerDone
	<-s.writerDone
}
