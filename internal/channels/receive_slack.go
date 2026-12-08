package channels

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	"otto/internal/channelmodel"
	"otto/internal/orderedjson"
)

const slackSocketConnectTimeout = 20 * time.Second
const slackSocketSendTimeout = 10 * time.Second
const slackIdleReconnect = 75 * time.Second
const slackClientPingInterval = 30 * time.Second
const slackCancelCheckInterval = time.Second

type PreparedInboundSink interface {
	InboundSink
	// Reserve arrival order before returning. Preparation runs under the sink's
	// separately owned lifetime, off the receive/heartbeat loop.
	SubmitPrepared(channelmodel.Integration, Adapter, Inbound, *WorkPermit, func(context.Context) (Inbound, bool)) bool
}
type SlackReceiveOptions struct {
	APIBase        string
	HTTP, Download *http.Client
	Adapter        *SlackAdapter
	Dialer         *websocket.Dialer
	Admission      *InboundAdmission
	Health         Health
	TempDir        string
	Seen           *slackDedupWindow
}
type slackOpenError struct {
	detail    string
	permanent bool
}

func (e slackOpenError) Error() string { return e.detail }
func openSlackSocket(ctx context.Context, client *http.Client, base, appToken string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(base, "/")+"/apps.connections.open", strings.NewReader(""))
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+appToken)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(request)
	if err != nil {
		return "", slackOpenError{detail: "Couldn't reach Slack (apps.connections.open): " + err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return "", slackOpenError{detail: "Slack rate-limited the Socket Mode connect (apps.connections.open)"}
	}
	raw, err := responseBytes(resp)
	if err != nil {
		return "", slackOpenError{detail: "Unreadable reply from Slack (apps.connections.open): " + err.Error()}
	}
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return "", slackOpenError{detail: "Unreadable reply from Slack (apps.connections.open): " + err.Error()}
	}
	if slackAtValue(value, "ok") != true {
		code, ok := slackAtString(value, "error")
		if !ok {
			code = "unknown"
		}
		return "", slackOpenError{detail: slackOpenErrorDetail(code), permanent: permanentSlackOpenError(code)}
	}
	if url, ok := slackAtString(value, "url"); ok {
		return url, nil
	}
	return "", slackOpenError{detail: "Slack returned no Socket Mode URL"}
}
func slackContent(event any) any {
	if slackText(event, "subtype") == "message_changed" {
		return slackAtValue(event, "message")
	}
	return event
}
func slackPrototype(i channelmodel.Integration, event any) Inbound {
	content := slackContent(event)
	chat := slackFirstString(slackAtValue(content, "channel"), slackAtValue(event, "channel"))
	thread := slackFirstString(slackAtValue(content, "thread_ts"), slackAtValue(event, "thread_ts"), slackAtValue(content, "ts"), slackAtValue(event, "ts"))
	user := slackFirstString(slackAtValue(content, "user"), slackAtValue(event, "user"))
	msg := Inbound{WorkspaceID: i.WorkspaceID, InboundMessageID: slackText(content, "ts"), Thread: thread, Text: stripSlackMention(slackText(content, "text")), Edited: slackText(event, "subtype") == "message_changed"}
	if chat != nil {
		msg.Chat = *chat
	}
	if user != nil {
		msg.User = *user
	}
	// Source chooses the first string before filtering blank; a blank display
	// name does not fall through to real_name.
	name := slackFirstString(slackAtValue(content, "user_profile", "display_name"), slackAtValue(content, "user_profile", "real_name"))
	if name != nil && strings.TrimSpace(*name) != "" {
		msg.UserName = name
	}
	return msg
}
func prepareSlackInbound(ctx context.Context, i channelmodel.Integration, event any, download *http.Client, dir, token string) (Inbound, bool) {
	msg := slackPrototype(i, event)
	if slackDropReason(event) != "" || !IntegrationAdmits(i, msg.User) {
		return msg, false
	}
	content := slackContent(event)
	text := decodeSlackText(msg.Text)
	note := collectSlackAttachments(ctx, download, dir, content, token)
	switch {
	case text == "" && note == "":
		return msg, false
	case text == "":
		msg.Text = "[The user sent attachment(s) with no message text — read them and act:]\n" + note
	case note == "":
		msg.Text = text
	default:
		msg.Text = text + "\n\n" + note
	}
	return msg, msg.Chat != ""
}

type slackReadResult struct {
	kind int
	data []byte
	err  error
}
type slackSocket struct {
	conn      *websocket.Conn
	write     sync.Mutex
	mu        sync.Mutex
	lastFrame time.Time
}

func (s *slackSocket) seenFrame() { s.mu.Lock(); s.lastFrame = time.Now(); s.mu.Unlock() }
func (s *slackSocket) idleFor() time.Duration {
	s.mu.Lock()
	at := s.lastFrame
	s.mu.Unlock()
	return time.Since(at)
}
func (s *slackSocket) send(kind int, data []byte) error {
	s.write.Lock()
	defer s.write.Unlock()
	if err := s.conn.SetWriteDeadline(time.Now().Add(slackSocketSendTimeout)); err != nil {
		return err
	}
	return s.conn.WriteMessage(kind, data)
}
func (s *slackSocket) ack(envelope string) error {
	body := orderedjson.New()
	body.Set("envelope_id", envelope)
	raw, err := orderedjson.Marshal(body)
	if err != nil {
		return err
	}
	return s.send(websocket.TextMessage, raw)
}
func (s *slackSocket) read(ctx context.Context, results chan<- slackReadResult) {
	for {
		kind, data, err := s.conn.ReadMessage()
		if err == nil {
			s.seenFrame()
			if kind == websocket.TextMessage && !utf8.Valid(data) {
				err = errors.New("UTF-8 encoding error")
			}
		}
		select {
		case results <- slackReadResult{kind, data, err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

type slackPendingNotices struct {
	mu   sync.Mutex
	keys map[string]bool
	work sync.WaitGroup
}

func (p *slackPendingNotices) contains(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keys[key]
}
func (p *slackPendingNotices) insert(key string) { p.mu.Lock(); p.keys[key] = true; p.mu.Unlock() }
func (p *slackPendingNotices) remove(key string) { p.mu.Lock(); delete(p.keys, key); p.mu.Unlock() }

// RunSlack uses the real Web API and Socket Mode protocol. A generation owns
// its socket, receive loop and bounded rejection notices; admitted preparation
// and agent turns belong to the separately owned bridge sink.
func RunSlack(ctx context.Context, i channelmodel.Integration, botToken, appToken string, sink PreparedInboundSink, o SlackReceiveOptions) error {
	if ctx == nil || nilReceiveDependency(sink) || o.Admission == nil {
		return errors.New("Slack receiver requires lifetime, prepared inbound bridge and shared admission")
	}
	base := o.APIBase
	if base == "" {
		base = "https://slack.com/api"
	}
	client := o.HTTP
	if client == nil {
		client = buildHTTPClient(30 * time.Second)
	}
	download := o.Download
	if download == nil {
		download = buildHTTPClient(120 * time.Second)
	}
	adapter := o.Adapter
	if adapter == nil {
		normal, upload := sharedOutboundClients()
		adapter = slackAt(botToken, base, normal, upload)
	}
	dir := o.TempDir
	if dir == "" {
		dir = os.TempDir()
	}
	// Own an immutable receive-generation copy; never mutate the shared transport.
	adapterCopy := *adapter
	adapterCopy.threadDir = dir
	adapter = &adapterCopy
	sweepSlackAttachments(dir, slackAttachmentMaxAge)
	seen := o.Seen
	if seen == nil {
		seen = sharedSlackSeen(botToken)
	}
	health := o.Health
	if health.registry == nil {
		health = DefaultListenerHealth().Begin(i.WorkspaceID, channelmodel.Slack)
	}
	pending := &slackPendingNotices{keys: map[string]bool{}}
	defer pending.work.Wait()
	backoff := 3 * time.Second
	for ctx.Err() == nil {
		url, err := openSlackSocket(ctx, client, base, appToken)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			permanent := false
			var openErr slackOpenError
			if errors.As(err, &openErr) {
				permanent = openErr.permanent
			}
			if permanent {
				backoff = 60 * time.Second
			}
			health.Failed(err.Error(), permanent)
			if !sleepReceive(ctx, backoff) {
				return nil
			}
			backoff = min(backoff*2, 60*time.Second)
			continue
		}
		dialer := websocket.Dialer{HandshakeTimeout: slackSocketConnectTimeout}
		if o.Dialer != nil {
			dialer = *o.Dialer
			dialer.HandshakeTimeout = slackSocketConnectTimeout
		}
		dialCtx, cancel := context.WithTimeout(ctx, slackSocketConnectTimeout)
		conn, resp, err := dialer.DialContext(dialCtx, url, nil)
		cancel()
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if ctx.Err() != nil {
			if conn != nil {
				_ = conn.Close()
			}
			return nil
		}
		if err != nil {
			why := redactSlackSocketURL(err.Error(), url)
			if errors.Is(err, context.DeadlineExceeded) {
				why = "Socket Mode connect timed out after 20s (network down or Slack unreachable)"
			} else {
				why = "Socket Mode connect failed: " + why
			}
			health.Failed(why, false)
			if !sleepReceive(ctx, backoff) {
				return nil
			}
			backoff = min(backoff*2, 60*time.Second)
			continue
		}
		reason, failed := runSlackSocket(ctx, conn, url, i, botToken, sink, o.Admission, adapter, download, dir, seen, pending, health, &backoff)
		if ctx.Err() != nil {
			return nil
		}
		if failed {
			health.Failed(reason, false)
		} else {
			health.Reconnecting(reason)
		}
		if !sleepReceive(ctx, backoff) {
			return nil
		}
		backoff = min(backoff*2, 60*time.Second)
	}
	return nil
}
func runSlackSocket(ctx context.Context, conn *websocket.Conn, url string, i channelmodel.Integration, botToken string, sink PreparedInboundSink, admission *InboundAdmission, adapter *SlackAdapter, download *http.Client, dir string, seen *slackDedupWindow, pending *slackPendingNotices, health Health, backoff *time.Duration) (string, bool) {
	socket := &slackSocket{conn: conn, lastFrame: time.Now()}
	conn.SetReadLimit(64 * 1024 * 1024)
	conn.SetReadFrameLimit(16 * 1024 * 1024)
	conn.SetPingHandler(func(data string) error { socket.seenFrame(); return socket.send(websocket.PongMessage, []byte(data)) })
	conn.SetPongHandler(func(string) error { socket.seenFrame(); return nil })
	conn.SetCloseHandler(func(int, string) error { return nil })
	readCtx, cancelRead := context.WithCancel(ctx)
	results := make(chan slackReadResult, 1)
	readerDone := make(chan struct{})
	go func() { defer close(readerDone); socket.read(readCtx, results) }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	connectionDone := make(chan struct{})
	defer func() { close(connectionDone); stop(); cancelRead(); _ = conn.Close(); <-readerDone }()
	noticeACKs := make(chan string, 8)
	tick := time.NewTicker(slackCancelCheckInterval)
	defer tick.Stop()
	lastPing := time.Now()
	for {
		if ctx.Err() != nil {
			return "", false
		}
		if socket.idleFor() >= slackIdleReconnect {
			return fmt.Sprintf("No frames from Slack for %ds — connection presumed dead", int(socket.idleFor()/time.Second)), true
		}
		if time.Since(lastPing) >= slackClientPingInterval {
			lastPing = time.Now()
			if err := socket.send(websocket.PingMessage, nil); err != nil {
				return "Probe ping failed: " + err.Error(), true
			}
		}
		var frame slackReadResult
		select {
		case <-ctx.Done():
			return "", false
		case <-tick.C:
			continue
		case id := <-noticeACKs:
			if err := socket.ack(id); err != nil {
				return "Rejection ack failed: " + err.Error(), true
			}
			continue
		case frame = <-results:
		}
		if frame.err != nil {
			var closed *websocket.CloseError
			if errors.As(frame.err, &closed) {
				return "Slack closed the connection", true
			}
			return "WebSocket error: " + redactSlackSocketURL(frame.err.Error(), url), true
		}
		if frame.kind != websocket.TextMessage {
			continue
		}
		value, err := orderedjson.Decode(frame.data)
		if err != nil {
			continue
		}
		typ := slackText(value, "type")
		switch typ {
		case "hello":
			*backoff = 3 * time.Second
			health.Connected()
		case "disconnect":
			reason, ok := slackAtString(value, "reason")
			if !ok {
				reason = "unspecified"
			}
			if reason == "link_disabled" {
				return "Slack disabled Socket Mode for this app (link_disabled) — turn Socket Mode back on in the app settings", true
			}
			return "Slack asked to reconnect (" + reason + ")", false
		case "events_api":
			id := slackText(value, "envelope_id")
			event := slackAtValue(value, "payload", "event")
			prototype := slackPrototype(i, event)
			key := prototype.Chat + ":" + slackDedupTimestamp(event)
			if pending.contains(key) {
				continue
			}
			duplicate := seen.contains(key)
			skipped := ""
			if !duplicate {
				skipped = slackDropReason(event)
			}
			if skipped != "" {
				seen.insert(key, slackDedupCap)
			}
			if !duplicate && skipped == "" {
				result := admission.AdmitChat("slack:"+i.WorkspaceID, prototype.Chat, prototype.Thread, prototype.Text, prototype.Edited)
				switch result.Kind {
				case AdmissionRetry:
					health.Failed("Inbound message queue is full; Slack will retry unacknowledged events", false)
					continue
				case AdmissionBusy:
					pending.insert(key)
					pending.work.Add(1)
					go func() {
						defer pending.work.Done()
						defer result.Close()
						defer pending.remove(key)
						var err error
						if IntegrationAdmits(i, prototype.User) && prototype.Chat != "" {
							_, err = adapter.SendNotice(ctx, prototype.Chat, prototype.Thread, BusyReply)
						}
						if err == nil {
							seen.insert(key, slackDedupCap)
							select {
							case noticeACKs <- id:
							case <-connectionDone:
							case <-ctx.Done():
							}
						}
					}()
					continue
				case AdmissionWork:
					if !sink.SubmitPrepared(i, adapter, prototype, result.Work, func(workCtx context.Context) (Inbound, bool) {
						return prepareSlackInbound(workCtx, i, event, download, dir, botToken)
					}) {
						result.Close()
						continue
					}
					seen.insert(key, slackDedupCap)
				}
			}
			if id != "" {
				if err := socket.ack(id); err != nil {
					return "Event ack failed: " + err.Error(), true
				}
			}
			health.Event()
		default:
			if id, ok := slackAtString(value, "envelope_id"); ok && id != "" {
				// Source's generic-envelope branch writes the raw id directly.
				if err := socket.send(websocket.TextMessage, []byte(`{"envelope_id":"`+id+`"}`)); err != nil {
					return "Envelope ack failed: " + err.Error(), true
				}
			}
		}
	}
}
