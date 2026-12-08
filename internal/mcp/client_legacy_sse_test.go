//go:build !otto_mcp_provider_disabled

package mcp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type legacySSEFixtureRoundTripper func(*http.Request) (*http.Response, error)

func (f legacySSEFixtureRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestLegacySSEReopenRepliesAndNoReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	const base = "http://fixture.invalid/events"
	const credential = "synthetic-legacy-header"
	pooled := buildPooledClient(ServerDetail{
		Transport: "sse", URL: new(base), Command: "must-not-run",
		Headers: map[string]string{"X-Auth": "superseded"},
	}, nil, map[string]string{"X-Auth": credential})
	defer pooled.Close()
	if pooled.transport.Kind != "sse" || pooled.transport.Command != "" || pooled.transport.Headers["X-Auth"] != credential {
		t.Fatal("saved SSE row did not resolve to its own remote transport")
	}
	// A new stream on every open, with no socket, subprocess or URL lookup.
	for _, closeBeforeReply := range []bool{false, true} {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		var streamContext context.Context
		var calls, initializes, initialized int
		pingAnswered := make(chan struct{}, 1)
		client := &http.Client{Transport: legacySSEFixtureRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("X-Auth") != credential || r.URL.Host != "fixture.invalid" {
				t.Error("fixture header or origin changed")
				return nil, errors.New("unexpected fixture request")
			}
			switch r.Method {
			case http.MethodGet:
				streamContext = r.Context()
				context.AfterFunc(r.Context(), func() { writer.Close() })
				go func() {
					_, _ = io.WriteString(writer, ": open\r\n\r\nevent: endpoint\r\ndata: /messages?session=one\r\n\r\n")
				}()
				if r.URL.Path != "/events" || r.Header.Get("Accept") != "text/event-stream" {
					t.Error("legacy GET differs from predecessor")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: reader, Header: http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}}, nil
			case http.MethodPost:
				defer r.Body.Close()
				if r.URL.Path != "/messages" || r.URL.RawQuery != "session=one" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("legacy POST differs from negotiated endpoint")
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				msg, err := decodeClientJSON(raw)
				if err != nil {
					return nil, err
				}
				accepted := &http.Response{StatusCode: http.StatusAccepted, Body: http.NoBody, Header: make(http.Header)}
				obj := clientObject(msg)
				if obj["method"] == nil {
					if obj["id"] != "fixture-ping" || obj["result"] == nil {
						t.Error("unexpected server-request reply")
						return nil, errors.New("unexpected fixture answer")
					}
					pingAnswered <- struct{}{}
					return accepted, nil
				}
				switch obj["method"] {
				case "initialize":
					initializes++
					_, err = io.WriteString(writer, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\",\"capabilities\":{},\"serverInfo\":{\"name\":\"fixture\",\"version\":\"1\"}}}\n\n")
					return accepted, err
				case "notifications/initialized":
					initialized++
					return accepted, nil
				case "tools/list", "tools/call":
					calls++
				default:
					t.Error("unexpected fixture RPC")
					return nil, errors.New("unexpected fixture RPC")
				}
				if closeBeforeReply {
					_ = writer.Close()
					return accepted, nil
				}
				_, err = io.WriteString(writer, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":\"fixture-ping\",\"method\":\"ping\"}\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":9,\"result\":{\"wrong\":true}}\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\ndata: \"result\":{\"value\":\"fixture-ok\"}}\n\n")
				return accepted, err
			default:
				t.Error("unexpected fixture method")
				return nil, errors.New("unexpected fixture method")
			}
		})}
		startup, stopStartup := context.WithCancel(ctx)
		session, err := openLegacySSE(startup, ctx, client, pooled.transport)
		stopStartup()
		if err != nil {
			t.Fatal(err)
		}
		if streamContext.Err() != nil {
			t.Fatal("completed startup canceled a healthy SSE stream")
		}
		live := &liveSession{nextID: 2, sse: session}
		if closeBeforeReply {
			// A retry would try the ordinary opener and return a different
			// error. Drive the real caller's retry decision from a warm slot.
			caller := NewClient(Transport{Kind: "fixture-no-fallback"})
			caller.slots[0].session = live
			denied := errors.New("fixture workspace denied")
			_, err = caller.op(ctx, map[string]any{"method": "tools/call"}, func(context.Context) error { return denied })
			if !errors.Is(err, denied) || calls != 0 {
				t.Fatal("revoked caller reached the warm SSE peer")
			}
			_, err = caller.op(ctx, map[string]any{"method": "tools/call"}, nil)
			caller.Close()
			if !errors.Is(err, errLegacySSEClosed) {
				t.Fatalf("accepted POST was replayable or lost its original error: %v", err)
			}
		} else {
			result, notDelivered, err := live.run(ctx, pooled.transport, map[string]any{"method": "tools/list"})
			if err != nil || notDelivered || clientObject(result)["value"] != "fixture-ok" {
				t.Fatalf("did not receive exactly the matching stream reply: %v", err)
			}
			select {
			case <-pingAnswered:
			case <-ctx.Done():
				t.Fatal("server ping was not answered on the negotiated endpoint")
			}
		}
		live.close()
		if streamContext.Err() == nil || calls != 1 || initializes != 1 || initialized != 1 {
			t.Fatalf("SSE stop did not cancel the stream or got %d requests", calls)
		}
		if _, notDelivered, err := session.request(ctx, nil, 3); !notDelivered || !errors.Is(err, errLegacySSEClosed) || calls != 1 {
			t.Fatal("closed stream attempted delivery")
		}
	}
}

func TestLegacySSEEndpointAdmissionAndEventLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, data := range []string{
		"event: endpoint\ndata: http://somewhere.invalid/messages\n\n",
		"event: endpoint\ndata: " + strings.Repeat("x", MaxBodyBytes+1) + "\n\n",
	} {
		gets, posts := 0, 0
		client := &http.Client{Transport: legacySSEFixtureRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodGet {
				gets++
			} else {
				posts++
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(data)), Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
		})}
		session, err := openLegacySSE(ctx, ctx, client, Transport{URL: "http://fixture.invalid/events"})
		if session != nil {
			session.close()
		}
		if err == nil || gets != 1 || posts != 0 {
			t.Fatal("unusable endpoint was accepted or dispatched")
		}
	}
}
