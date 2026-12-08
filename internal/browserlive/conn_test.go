package browserlive

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"otto/internal/browser"
	"strings"
	"testing"
	"time"
)

func pipeConn(t *testing.T) (*CDPConn, *EventStream, net.Conn) {
	t.Helper()
	ours, theirs := net.Pipe()
	c, events := StartCDP(ours, ours)
	t.Cleanup(func() {
		theirs.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := c.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return c, events, theirs
}
func readCommand(t *testing.T, r io.Reader) map[string]any {
	t.Helper()
	b, e := ReadCDPMessage(bufio.NewReader(r), CDPMaxMessageBytes)
	if e != nil {
		t.Fatal(e)
	}
	var v map[string]any
	if e = json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func sendFrame(t *testing.T, w io.Writer, s string) {
	t.Helper()
	if _, e := io.WriteString(w, s+"\x00"); e != nil {
		t.Fatal(e)
	}
}
func TestPipeRepliesAndFlatSessionRoutes(t *testing.T) {
	c, events, peer := pipeConn(t)
	session := NewEventStream()
	c.Route("S1", session)
	defer session.Close()
	done := make(chan error, 1)
	go func() {
		v, e := c.Call(context.Background(), "Page.navigate", map[string]any{"url": "https://example.com/"}, "S1")
		if e == nil && string(v) != `{"frameId":"F"}` {
			e = errors.New("wrong result")
		}
		done <- e
	}()
	cmd := readCommand(t, peer)
	if cmd["method"] != "Page.navigate" || cmd["sessionId"] != "S1" {
		t.Fatal(cmd)
	}
	sendFrame(t, peer, `{"method":"Page.frameNavigated","sessionId":"S1","params":{"frame":{}}}`)
	sendFrame(t, peer, `{"method":"Target.targetCrashed","params":{"targetId":"T"}}`)
	raw, _ := json.Marshal(map[string]any{"id": cmd["id"], "result": map[string]string{"frameId": "F"}})
	sendFrame(t, peer, string(raw))
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ev, e := session.Next(ctx)
	if e != nil || ev.Method != "Page.frameNavigated" {
		t.Fatal(ev, e)
	}
	ev.Release()
	ev, e = events.Next(ctx)
	if e != nil || ev.Method != "Target.targetCrashed" {
		t.Fatal(ev, e)
	}
	ev.Release()
}
func TestPipeProtocolErrorEOFAndCancel(t *testing.T) {
	c, _, peer := pipeConn(t)
	done := make(chan error, 1)
	go func() { _, e := c.Call(context.Background(), "Fetch.enable", map[string]any{}, ""); done <- e }()
	cmd := readCommand(t, peer)
	raw, _ := json.Marshal(map[string]any{"id": cmd["id"], "error": map[string]any{"code": -32601, "message": "nope"}})
	sendFrame(t, peer, string(raw))
	var ce *browser.CDPError
	if e := <-done; !errors.As(e, &ce) || ce.Kind != browser.CDPProtocol {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, e := c.Call(ctx, "Page.reload", nil, ""); done <- e }()
	readCommand(t, peer)
	if c.PendingCount() != 1 {
		t.Fatal("pending call not registered")
	}
	cancel()
	if !errors.Is(<-done, context.Canceled) {
		t.Fatal("canceled call")
	}
	if c.PendingCount() != 0 {
		t.Fatal("retained canceled reply")
	}
	go func() { _, e := c.Call(context.Background(), "Page.reload", nil, ""); done <- e }()
	readCommand(t, peer)
	peer.Close()
	if e := <-done; !errors.As(e, &ce) || ce.Kind != browser.CDPClosed {
		t.Fatal(e)
	}
	if !c.IsClosed() {
		t.Fatal("EOF not closed")
	}
	if _, e := c.Call(context.Background(), "Page.reload", map[string]any{}, ""); !errors.As(e, &ce) || ce.Kind != browser.CDPClosed {
		t.Fatal(e)
	}
}
func TestPipeCommandAndReadBounds(t *testing.T) {
	var v map[string]any
	json.Unmarshal(BuildCDPCommand(3, "Input.insertText", map[string]string{"text": "x"}, "S"), &v)
	if v["id"] != float64(3) || v["sessionId"] != "S" {
		t.Fatal(v)
	}
	json.Unmarshal(BuildCDPCommand(4, "Browser.getVersion", nil, ""), &v)
	if _, ok := v["sessionId"]; ok { // decode into fresh map: JSON does not remove prior map keys.
		v = nil
		json.Unmarshal(BuildCDPCommand(4, "Browser.getVersion", nil, ""), &v)
		if _, ok = v["sessionId"]; ok {
			t.Fatal(v)
		}
	}
	for _, s := range []string{"12345678901\x00", "12345678901"} {
		if _, e := ReadCDPMessage(bufio.NewReader(strings.NewReader(s)), 10); e == nil {
			t.Fatal("oversized message accepted")
		}
	}
	if b, e := ReadCDPMessage(bufio.NewReader(strings.NewReader("partial")), 10); e != io.EOF || b != nil {
		t.Fatal(b, e)
	}
}
func TestPipeStalledOutputAndByteBudgetFailClosed(t *testing.T) {
	for _, size := range []int{256, 1 << 20} {
		c, _, _ := pipeConn(t)
		limit := 4096
		if size == 1<<20 {
			limit = 40
		}
		for n := 0; n < limit; n++ {
			c.Send("Input.insertText", map[string]any{"text": strings.Repeat("x", size)}, "S")
			if c.IsClosed() {
				break
			}
		}
		if !c.IsClosed() {
			t.Fatal("output budget not enforced")
		}
	}
}
func TestPipeEventFloodFailsWaiter(t *testing.T) {
	c, _, peer := pipeConn(t)
	done := make(chan error, 1)
	go func() { _, e := c.Call(context.Background(), "Page.reload", nil, ""); done <- e }()
	readCommand(t, peer)
	// Source conn.rs completes flood writes before starting its closure budget.
	for i := 0; i < 4096; i++ {
		if _, e := io.WriteString(peer, "{\"method\":\"Fetch.requestPaused\",\"params\":{}}\x00"); e != nil {
			break
		}
	}
	select {
	case <-c.Closed():
	case <-time.After(time.Second):
		t.Fatal("event flood did not close")
	}
	e := <-done
	var ce *browser.CDPError
	if !errors.As(e, &ce) || ce.Kind != browser.CDPClosed {
		t.Fatal(e)
	}
}
func TestPipePendingAdmissionBound(t *testing.T) {
	c, _, peer := pipeConn(t)
	go io.Copy(io.Discard, peer)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1024)
	for i := 0; i < 1024; i++ {
		go func() { _, e := c.Call(ctx, "Page.reload", nil, ""); done <- e }()
	}
	deadline := time.Now().Add(time.Second)
	for c.PendingCount() < CDPQueueMessages && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if c.PendingCount() > 256 {
		t.Fatal("pending budget")
	}
	cancel()
	for i := 0; i < 1024; i++ {
		<-done
	}
	if c.PendingCount() != 0 {
		t.Fatal("pending leaked")
	}
}
func TestPipeSustainedEventDrainReleasesBytes(t *testing.T) {
	c, events, peer := pipeConn(t)
	event := `{"method":"Target.targetInfoChanged","params":{"title":"` + strings.Repeat("x", 4096) + `"}}` + "\x00"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for batch := 0; batch < 100; batch++ {
		sent := make(chan error, 1)
		go func() {
			for i := 0; i < 100; i++ {
				if _, e := io.WriteString(peer, event); e != nil {
					sent <- e
					return
				}
			}
			sent <- nil
		}()
		for i := 0; i < 100; i++ {
			e, err := events.Next(ctx)
			if err != nil {
				t.Fatal(err)
			}
			e.Release()
		}
		if e := <-sent; e != nil {
			t.Fatal(e)
		}
	}
	if c.IsClosed() {
		t.Fatal("sustained drain exhausted budget")
	}
	done := make(chan error, 1)
	go func() {
		v, e := c.Call(ctx, "Browser.getVersion", map[string]any{}, "")
		if e == nil && string(v) != `{"product":"fixture"}` {
			e = errors.New("reply routing after drain")
		}
		done <- e
	}()
	cmd := readCommand(t, peer)
	reply, _ := json.Marshal(map[string]any{"id": cmd["id"], "result": map[string]string{"product": "fixture"}})
	sendFrame(t, peer, string(reply))
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

type zeroTerminatorWriter struct{}

func (zeroTerminatorWriter) Write(p []byte) (int, error) {
	if len(p) == 1 && p[0] == 0 {
		return 0, nil
	}
	return len(p), nil
}
func TestPipeTerminatorShortWrite(t *testing.T) {
	if !errors.Is(writeFrame(zeroTerminatorWriter{}, []byte("x")), io.ErrShortWrite) {
		t.Fatal("accepted incomplete frame")
	}
}

func TestPipeOptionalEmptySession(t *testing.T) {
	empty := ""
	var command map[string]any
	if e := json.Unmarshal(BuildCDPCommandOptional(1, "Page.reload", nil, &empty), &command); e != nil {
		t.Fatal(e)
	}
	if session, ok := command["sessionId"]; !ok || session != "" {
		t.Fatal(command)
	}
	c, browserEvents, peer := pipeConn(t)
	route := NewEventStream()
	defer route.Close()
	c.Route("", route)
	sendFrame(t, peer, `{"method":"Page.frameNavigated","sessionId":"","params":{}}`)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	event, e := route.Next(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer event.Release()
	if !event.SessionPresent || event.SessionID != "" {
		t.Fatal(event)
	}
	sendFrame(t, peer, `{"method":"Target.targetCrashed","params":{}}`)
	event, e = browserEvents.Next(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer event.Release()
	if event.SessionPresent {
		t.Fatal("missing session became empty session")
	}
}
func TestPipeEventByteBudgetBeforeCount(t *testing.T) {
	c, _, peer := pipeConn(t)
	frame := `{"method":"Target.targetInfoChanged","params":{"title":"` + strings.Repeat("x", 1<<20) + `"}}` + "\x00"
	// The source's unchanged 2s closure assertion begins after the attempt loop;
	// frame construction, transmission and their backpressure are outside it.
	for i := 0; i < 16; i++ {
		if _, e := io.WriteString(peer, frame); e != nil {
			break
		}
	}
	select {
	case <-c.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("event byte budget not enforced before count cap")
	}
}
