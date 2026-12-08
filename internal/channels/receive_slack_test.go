package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"sync"
	"testing"
	"time"
)

type slackRecordingSink struct {
	mu       sync.Mutex
	messages []Inbound
	wg       sync.WaitGroup
}

func (s *slackRecordingSink) Submit(i channelmodel.Integration, a Adapter, m Inbound, p *WorkPermit) bool {
	s.mu.Lock()
	s.messages = append(s.messages, m)
	s.mu.Unlock()
	p.Close()
	return true
}
func (s *slackRecordingSink) SubmitPrepared(i channelmodel.Integration, a Adapter, m Inbound, p *WorkPermit, prepare func(context.Context) (Inbound, bool)) bool {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		value, ok := prepare(context.Background())
		if !ok {
			p.Close()
			return
		}
		s.Submit(i, a, value, p)
	}()
	return true
}
func TestSlackActualSocketModeHelloAckDedupAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &slackRecordingSink{}
	acks := make(chan string, 4)
	opened := make(chan struct{})
	var base string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/apps.connections.open":
			if r.Header.Get("Authorization") != "Bearer xapp-fixture" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Error("source app credential/form headers", r.Header)
			}
			fmt.Fprintf(w, `{"ok":true,"url":%q}`, "ws://"+r.Host+"/socket?ticket=synthetic")
		case "/socket":
			connection, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer connection.Close()
			close(opened)
			_ = connection.WriteJSON(map[string]any{"type": "hello"})
			event := `{"type":"events_api","envelope_id":"e1","payload":{"event":{"type":"message","channel":"C1","user":"U1","ts":"1785255600.5","text":"<@BOT> if a &lt; b"}}}`
			if err := connection.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
				t.Error(err)
				return
			}
			for i := 0; i < 2; i++ {
				_, raw, err := connection.ReadMessage()
				if err != nil {
					return
				}
				var ack map[string]string
				_ = json.Unmarshal(raw, &ack)
				acks <- ack["envelope_id"]
				if i == 0 {
					_ = connection.WriteMessage(websocket.TextMessage, []byte(event))
				}
			}
			_, _, _ = connection.ReadMessage()
		default:
			t.Error("unexpected route", r.URL)
			w.WriteHeader(404)
		}
	}))
	base = server.URL
	defer server.Close()
	health := NewListenerHealth()
	done := make(chan error, 1)
	go func() {
		done <- RunSlack(ctx, channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Slack, AllowedUsers: "U1"}, "xoxb-fixture", "xapp-fixture", sink, SlackReceiveOptions{APIBase: base + "/api", HTTP: server.Client(), Download: server.Client(), Admission: NewInboundAdmission(), Health: health.Begin("w", channelmodel.Slack), TempDir: t.TempDir(), Seen: newSlackDedupWindow()})
	}()
	<-opened
	for i := 0; i < 2; i++ {
		select {
		case ack := <-acks:
			if ack != "e1" {
				t.Fatal(ack)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Socket Mode ACK missing")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Socket Mode ignored cancel")
	}
	sink.wg.Wait()
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.messages) != 1 {
		t.Fatal(sink.messages)
	}
	m := sink.messages[0]
	if m.Text != "if a < b" || m.Chat != "C1" || m.Thread == nil || *m.Thread != "1785255600.5" {
		t.Fatal(m)
	}
}
