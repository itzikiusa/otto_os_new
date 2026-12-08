package redis

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func readFixtureCommand(r *bufio.Reader) ([]string, error) {
	line, e := r.ReadString('\n')
	if e != nil {
		return nil, e
	}
	n, e := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "*")))
	if e != nil {
		return nil, e
	}
	out := make([]string, n)
	for i := range out {
		line, e = r.ReadString('\n')
		if e != nil {
			return nil, e
		}
		size, e := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "$")))
		if e != nil {
			return nil, e
		}
		raw := make([]byte, size+2)
		if _, e = io.ReadFull(r, raw); e != nil {
			return nil, e
		}
		out[i] = string(raw[:size])
	}
	return out, nil
}

type fixturePeer struct {
	mu     sync.Mutex
	seen   [][]string
	done   chan struct{}
	server net.Conn
}

func pipeFixture(t *testing.T, eval func([]string) string) (net.Conn, *fixturePeer) {
	t.Helper()
	a, b := net.Pipe()
	p := &fixturePeer{done: make(chan struct{}), server: b}
	t.Cleanup(func() {
		a.Close()
		b.Close()
		select {
		case <-p.done:
		case <-time.After(time.Second):
			t.Error("peer did not stop")
		}
	})
	go func() {
		defer close(p.done)
		defer b.Close()
		r := bufio.NewReader(b)
		for {
			cmd, e := readFixtureCommand(r)
			if e != nil {
				return
			}
			p.mu.Lock()
			p.seen = append(p.seen, cmd)
			p.mu.Unlock()
			reply := "-ERR fixture SETINFO unsupported\r\n"
			if len(cmd) < 2 || cmd[0] != "CLIENT" || cmd[1] != "SETINFO" {
				reply = eval(cmd)
			}
			for i := 0; i < len(reply); i += 3 {
				if _, e = b.Write([]byte(reply[i:min(i+3, len(reply))])); e != nil {
					return
				}
			}
		}
	}()
	return a, p
}
func (p *fixturePeer) count(verb string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, v := range p.seen {
		if v[0] == verb {
			n++
		}
	}
	return n
}
func args(s ...string) [][]byte {
	out := make([][]byte, len(s))
	for i := range s {
		out[i] = []byte(s[i])
	}
	return out
}
func TestTransportAuthSelectPipelineAndNestedErrors(t *testing.T) {
	conn, peer := pipeFixture(t, func(cmd []string) string {
		switch cmd[0] {
		case "PING":
			return "+PONG\r\n"
		case "FAIL":
			return "-ERR rejected\r\n"
		case "EXEC":
			return "*3\r\n:11\r\n-ERR sibling\r\n$2\r\nok\r\n"
		default:
			return "+OK\r\n"
		}
	})
	c, e := fromStream(context.Background(), conn, "fixture", "fixture-secret", 3, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.close()
	values, e := c.pipeline(context.Background(), [][][]byte{args("PING"), args("FAIL"), args("EXEC")})
	if e != nil {
		t.Fatal(e)
	}
	if string(values[0].text) != "PONG" || values[1].kind != '-' || len(values[2].items) != 3 || values[2].items[1].kind != '-' {
		t.Fatal("raw errors/siblings lost", values)
	}
	if !c.alive() {
		t.Fatal("server error retired healthy transport")
	}
	peer.mu.Lock()
	seen := fmt.Sprint(peer.seen)
	peer.mu.Unlock()
	if !strings.Contains(seen, "AUTH fixture fixture-secret") || !strings.Contains(seen, "SELECT 3") {
		t.Fatal("AUTH/SELECT omitted")
	}
}
func TestTransportOversizedFailedWriteIsRetiredNeverReplayed(t *testing.T) {
	conn, peer := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "SET" {
			return "$1000000000\r\n"
		}
		return "+OK\r\n"
	})
	c, e := fromStream(context.Background(), conn, "", "", 0, limits{128, 16, 4}, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.close()
	if _, e = c.pipeline(context.Background(), [][][]byte{args("SET", "key", "already-applied")}); e == nil || !strings.Contains(e.Error(), "receive budget") {
		t.Fatal("oversized header accepted", e)
	}
	if c.alive() {
		t.Fatal("failed write transport alive")
	}
	if _, e = c.pipeline(context.Background(), [][][]byte{args("SET", "key", "again")}); e == nil {
		t.Fatal("retired transport reused")
	}
	if peer.count("SET") != 1 {
		t.Fatal("write replayed")
	}
}
func TestTransportPipelineSharedBudgetAndRequestReset(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		t.Run(strconv.FormatBool(overflow), func(t *testing.T) {
			conn, _ := pipeFixture(t, func(cmd []string) string { return "+" + strings.Repeat("x", 40) + "\r\n" })
			c, e := fromStream(context.Background(), conn, "", "", 0, limits{128, 16, 4}, time.Second)
			if e != nil {
				t.Fatal(e)
			}
			defer c.close()
			if overflow {
				_, e = c.pipeline(context.Background(), [][][]byte{args("PING"), args("PING"), args("PING")})
				if e == nil {
					t.Fatal("pipeline escaped shared byte limit")
				}
			} else {
				for i := 0; i < 10; i++ {
					if _, e = c.pipeline(context.Background(), [][][]byte{args("PING")}); e != nil {
						t.Fatal("operation budget failed to reset", e)
					}
				}
			}
		})
	}
}
func TestTransportActiveCancellationRetiresQueuedCancellationDoesNot(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	conn, _ := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "DELAY" {
			close(started)
			<-release
		}
		return "+OK\r\n"
	})
	c, e := fromStream(context.Background(), conn, "", "", 0, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.close()
	done := make(chan error, 1)
	go func() { _, e := c.pipeline(context.Background(), [][][]byte{args("DELAY")}); done <- e }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, e = c.pipeline(ctx, [][][]byte{args("PING")}); e == nil {
		t.Fatal("queued request ignored cancellation")
	}
	if !c.alive() {
		t.Fatal("queued cancellation killed active request")
	}
	close(release)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	blocked, peer := pipeFixture(t, func(cmd []string) string { return "" })
	other, e := fromStream(context.Background(), blocked, "", "", 0, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer other.close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel2()
	if _, e = other.pipeline(ctx2, [][][]byte{args("BLOCK")}); e == nil {
		t.Fatal("active command ignored cancellation")
	}
	if other.alive() {
		t.Fatal("active cancellation kept connection")
	}
	if peer.count("BLOCK") != 1 {
		t.Fatal("blocked command count")
	}
}
func TestTransportRESP3MapsRetainNonScalarKeysAttributesAndBinary(t *testing.T) {
	conn, _ := pipeFixture(t, func([]string) string { return "|1\r\n+attribute\r\n+ignored\r\n%1\r\n*2\r\n:1\r\n:2\r\n$1\r\n\xff\r\n" })
	c, e := fromStream(context.Background(), conn, "", "", 0, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.close()
	v, e := c.pipeline(context.Background(), [][][]byte{args("GET", "value")})
	if e != nil {
		t.Fatal(e)
	}
	if len(v) != 1 || v[0].kind != '|' || v[0].data.kind != '%' || len(v[0].data.items) != 2 || v[0].data.items[0].kind != '*' || v[0].data.items[1].text[0] != 255 {
		t.Fatal("RESP3 map/attribute/binary shape changed")
	}
}

func TestTransportGateHasSeparateBoundAndKeepsActiveConnection(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	conn, _ := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "DELAY" {
			close(started)
			<-release
		}
		return "+OK\r\n"
	})
	c, e := fromStream(context.Background(), conn, "", "", 0, defaultLimits(), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer c.close()
	c.gateWait = 10 * time.Millisecond
	done := make(chan error, 1)
	go func() { _, e := c.pipeline(context.Background(), [][][]byte{args("DELAY")}); done <- e }()
	<-started
	if _, e = c.pipeline(context.Background(), [][][]byte{args("PING")}); e == nil || !strings.Contains(e.Error(), "waiting for the cached connection") {
		t.Fatal("gate admission missing independent timeout", e)
	}
	if !c.alive() {
		t.Fatal("gate admission timeout retired active transport")
	}
	close(release)
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}

// Source's background connection driver observes idle EOF before a later cache
// acquisition. This test is staged during the coordinator's execution pause.
func TestTransportIdlePeerEOFIsObservedBeforeNextCommand(t *testing.T) {
	client, peer := pipeFixture(t, func([]string) string { return "+OK\r\n" })
	c, err := fromStream(context.Background(), client, "", "", 0, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	peer.server.Close()
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for c.alive() {
		select {
		case <-deadline.C:
			t.Fatal("idle EOF not retired before next command")
		case <-tick.C:
		}
	}
}

func TestPinnedSourceAUTHRejectsNonOKAndHidesRawServerDetail(t *testing.T) {
	for _, reply := range []string{"-WRONGPASS do-not-echo-server-detail\r\n", ":1\r\n", "*0\r\n"} {
		wire, _ := pipeFixture(t, func(cmd []string) string {
			if cmd[0] == "AUTH" {
				return reply
			}
			return "+OK\r\n"
		})
		c, err := fromStream(context.Background(), wire, "fixture", "fixture-secret", 0, defaultLimits(), time.Second)
		if c != nil {
			c.close()
		}
		if err == nil {
			t.Errorf("non-OK AUTH accepted: %q", reply)
			continue
		}
		if strings.Contains(err.Error(), "do-not-echo-server-detail") {
			t.Error("source authentication error boundary leaked raw server detail")
		}
	}
}
func TestPinnedSourceLegacyAUTHFallbackIsHandshakeOnly(t *testing.T) {
	wire, peer := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "AUTH" && len(cmd) == 3 {
			return "-ERR wrong number of arguments for 'auth' command\r\n"
		}
		return "+OK\r\n"
	})
	c, err := fromStream(context.Background(), wire, "fixture", "fixture-secret", 3, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal("old-server password-only handshake fallback lost", err)
	}
	defer c.close()
	if peer.count("AUTH") != 2 {
		t.Fatal("unexpected authentication fallback count")
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	var authentication [][]string
	for _, cmd := range peer.seen {
		if cmd[0] == "AUTH" {
			authentication = append(authentication, cmd)
		}
	}
	if len(authentication) != 2 || len(authentication[0]) != 3 || len(authentication[1]) != 2 || authentication[1][1] != "fixture-secret" {
		t.Fatal("legacy AUTH argument shape changed")
	}
}

func TestPinnedSourceClientAnnotationsAreSentAndIgnored(t *testing.T) {
	wire, peer := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "CLIENT" {
			return "-ERR unknown command\r\n"
		}
		return "+OK\r\n"
	})
	c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal("optional client annotations became fatal", err)
	}
	defer c.close()
	peer.mu.Lock()
	defer peer.mu.Unlock()
	foundName, foundVersion := false, false
	for _, cmd := range peer.seen {
		if reflect.DeepEqual(cmd, []string{"CLIENT", "SETINFO", "LIB-NAME", "redis-rs"}) {
			foundName = true
		}
		if reflect.DeepEqual(cmd, []string{"CLIENT", "SETINFO", "LIB-VER", "1.7.1"}) {
			foundVersion = true
		}
	}
	if !foundName || !foundVersion {
		t.Fatal("source client annotations omitted")
	}
}

func (p *fixturePeer) protocolCommands() [][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := [][]string{}
	for _, cmd := range p.seen {
		if len(cmd) > 1 && cmd[0] == "CLIENT" && cmd[1] == "SETINFO" {
			continue
		}
		out = append(out, cmd)
	}
	return out
}

func TestTransportLargePipelineDrainsRepliesWhileWriting(t *testing.T) {
	wire, _ := pipeFixture(t, func([]string) string { return "+OK\r\n" })
	c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	commands := make([][][]byte, 500)
	for i := range commands {
		commands[i] = command("ECHO", strings.Repeat("x", 500))
	}
	values, err := c.pipeline(context.Background(), commands)
	if err != nil || len(values) != len(commands) {
		t.Fatal("full-duplex pipeline stalled", len(values), err)
	}
}
func TestTransportResponseDeadlineDoesNotBecomeIdleDeadline(t *testing.T) {
	wire, _ := pipeFixture(t, func([]string) string { return "+PONG\r\n" })
	c, err := fromStream(context.Background(), wire, "", "", 0, defaultLimits(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	c.timeout = 30 * time.Millisecond
	if _, err = c.pipeline(context.Background(), [][][]byte{command("PING")}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if !c.alive() {
		t.Fatal("completed response deadline retired idle connection")
	}
	if _, err = c.pipeline(context.Background(), [][][]byte{command("PING")}); err != nil {
		t.Fatal("idle cached connection unusable", err)
	}
}

func TestPinnedSourceSELECTHandshakeErrorClassification(t *testing.T) {
	wire, _ := pipeFixture(t, func(cmd []string) string {
		if cmd[0] == "SELECT" {
			return "-ERR fixture database unavailable\r\n"
		}
		return "+OK\r\n"
	})
	c, err := fromStream(context.Background(), wire, "", "", 3, defaultLimits(), time.Second)
	if c != nil {
		c.close()
	}
	if err == nil || err.Error() != "Redis server refused to switch database - Server(ResponseError): fixture database unavailable" {
		t.Fatal("source SELECT handshake failure changed", err)
	}
}
