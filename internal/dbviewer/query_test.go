package dbviewer

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/redis"
	"otto/internal/dbdrivers/testwire"
)

type queryPeer struct {
	mu                     sync.Mutex
	commands               [][]string
	entered                chan struct{}
	release                chan struct{}
	enterOnce, releaseOnce sync.Once
	block                  bool
}

func (p *queryPeer) unblock() { p.releaseOnce.Do(func() { close(p.release) }) }
func readFixtureCommand(r *bufio.Reader) ([]string, error) {
	line, e := r.ReadString('\n')
	if e != nil {
		return nil, e
	}
	if len(line) < 3 || line[0] != '*' {
		return nil, fmt.Errorf("fixture expected RESP array")
	}
	count, e := strconv.Atoi(strings.TrimSpace(line[1:]))
	if e != nil || count < 0 || count > 1000 {
		return nil, fmt.Errorf("fixture bad argument count")
	}
	out := make([]string, count)
	for i := range out {
		line, e = r.ReadString('\n')
		if e != nil {
			return nil, e
		}
		if len(line) < 3 || line[0] != '$' {
			return nil, fmt.Errorf("fixture expected bulk")
		}
		n, e := strconv.Atoi(strings.TrimSpace(line[1:]))
		if e != nil || n < 0 || n > 1024*1024 {
			return nil, fmt.Errorf("fixture bad bulk")
		}
		raw := make([]byte, n+2)
		if _, e = io.ReadFull(r, raw); e != nil {
			return nil, e
		}
		out[i] = string(raw[:n])
	}
	return out, nil
}
func queryFixture(t *testing.T, block bool) (*Service, string, *queryPeer) {
	t.Helper()
	service, _, conn, _ := resolutionFixture(t)
	native := mustValue(redis.New())
	service.registry.drivers[model.Redis] = native
	peer := &queryPeer{entered: make(chan struct{}), release: make(chan struct{}), block: block}
	server := testwire.Listen(t, func(c net.Conn) {
		reader := bufio.NewReader(c)
		database := "0"
		for {
			command, e := readFixtureCommand(reader)
			if e != nil {
				return
			}
			peer.mu.Lock()
			peer.commands = append(peer.commands, append([]string{}, command...))
			peer.mu.Unlock()
			var response string
			switch command[0] {
			case "AUTH", "CLIENT":
				response = "+OK\r\n"
			case "SELECT":
				database = command[1]
				response = "+OK\r\n"
			case "GET":
				peer.enterOnce.Do(func() { close(peer.entered) })
				if peer.block {
					<-peer.release
				}
				v := "db" + database + " fixture@example.com"
				response = fmt.Sprintf("$%d\r\n%s\r\n", len(v), v)
			case "PING":
				response = "+PONG\r\n"
			case "INFO":
				value := "db0:keys=9,expires=0\r\ndb3:keys=2,expires=0\r\n"
				response = fmt.Sprintf("$%d\r\n%s\r\n", len(value), value)
			case "LRANGE":
				response = "*300\r\n"
				for i := 0; i < 300; i++ {
					response += "$1\r\nx\r\n"
				}
			default:
				response = "-ERR fixture unsupported command\r\n"
			}
			if _, e = io.WriteString(c, response); e != nil {
				return
			}
		}
	})
	t.Cleanup(peer.unblock)
	_, e := service.pool.Writer.Exec(`UPDATE connections SET params_json=? WHERE id=?`, fmt.Sprintf(`{"host":"127.0.0.1","port":%d}`, server.Port()), conn.ID)
	mustOK(t, e)
	t.Cleanup(func() { peer.unblock(); _ = service.CloseConnection(context.Background(), conn.ID) })
	return service, conn.ID, peer
}
func waitQueryStatus(t *testing.T, s *Service, id, user, qid, want string) QueryStatus {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		status := mustValue(s.QueryStatus(context.Background(), id, user, qid))
		if status.Status == want {
			return status
		}
		if time.Now().After(deadline) {
			t.Fatalf("status %s, want %s", status.Status, want)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestRunActualRedisWireCanonicalNodeMaskAndSingleHistory(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	ctx := auth.WithRequestCredential(context.Background(), auth.RequestCredential{})
	result := mustValue(s.Run(ctx, id, "alice", model.QueryRequest{Statement: "GET fixture", Node: testPtr("kdb:003/key:fixture"), Mask: testPtr(true)}))
	if !result.Masked || !strings.Contains(fmt.Sprint(result.Rows), "db3") || strings.Contains(fmt.Sprint(result.Rows), "fixture@example.com") {
		t.Fatal("mask or selected keyspace lost", result.Rows)
	}
	history := mustValue(s.repository.ListHistory(ctx, id, 100))
	if len(history) != 1 || !history[0].OK || history[0].UserID == nil || *history[0].UserID != "alice" {
		t.Fatal(history)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	selected := false
	for _, cmd := range peer.commands {
		selected = selected || len(cmd) == 2 && cmd[0] == "SELECT" && cmd[1] == "3"
	}
	if !selected {
		t.Fatal("driver never selected access-approved db3")
	}
}
func TestMCPRunActualRedisWireCapsRowsAndRefusesBeforeDriver(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	ctx := context.Background()
	_, e := s.RunReadOnly(ctx, id, "alice", model.QueryRequest{Statement: "SET fixture value"})
	if e == nil {
		t.Fatal("MCP write accepted")
	}
	peer.mu.Lock()
	count := len(peer.commands)
	peer.mu.Unlock()
	if count != 0 {
		t.Fatal("rejected MCP write touched driver")
	}
	r := mustValue(s.RunReadOnly(ctx, id, "alice", model.QueryRequest{Statement: "LRANGE fixture 0 -1", MaxRows: testPtr(uint64(500)), ConfirmWrite: true, Explain: true, Params: map[string]any{"injected": true}, QueryID: testPtr("ignored"), Offset: testPtr(uint64(100)), Cursor: "ignored"}))
	if len(r.Rows) != 200 || !r.Truncated || !r.Masked {
		t.Fatal("MCP result cap/mask", len(r.Rows), r.Truncated, r.Masked)
	}
	if status := mustValue(s.QueryStatus(ctx, id, "alice", "ignored")); status.Status != "unknown" {
		t.Fatal("MCP adopted client query ID")
	}
}
func TestLegacyDetachedQueryParksOnlyAfterObserverDisconnect(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := s.Run(ctx, id, "alice", model.QueryRequest{Statement: "GET fixture", QueryID: testPtr("q")})
		done <- e
	}()
	awaitQuerySignal(t, peer.entered)
	status := mustValue(s.QueryStatus(context.Background(), id, "alice", "q"))
	if status.Status != "running" || status.ElapsedMS == nil {
		t.Fatal(status)
	}
	cancel()
	if e := awaitQueryError(t, done); e != context.Canceled {
		t.Fatal(e)
	}
	if status := mustValue(s.QueryStatus(context.Background(), id, "alice", "q")); status.Status != "running" {
		t.Fatal("HTTP disconnect canceled legacy query", status)
	}
	peer.unblock()
	finished := waitQueryStatus(t, s, id, "alice", "q", "done")
	if finished.Result == nil || finished.Error != nil {
		t.Fatal(finished)
	}
	if h := mustValue(s.repository.ListHistory(context.Background(), id, 100)); len(h) != 1 || !h[0].OK {
		t.Fatal("detached history count", len(h))
	}
}
func TestGovernedQueryDoesNotDetachOnObserverDisconnect(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	policy := policyFor(id, "alice", []string{"discover", "db_query", "db_data"}, nil)
	_ = storePolicy(t, s.pool, policy)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, e := s.Run(ctx, id, "alice", model.QueryRequest{Statement: "GET fixture", QueryID: testPtr("q")})
		done <- e
	}()
	awaitQuerySignal(t, peer.entered)
	cancel()
	if e := awaitQueryError(t, done); e != context.Canceled {
		t.Fatal(e)
	}
	peer.unblock()
	waitQueryStatus(t, s, id, "alice", "q", "unknown")
	if h := mustValue(s.repository.ListHistory(context.Background(), id, 100)); len(h) != 0 {
		t.Fatal("canceled governed request recorded a result")
	}
}

func awaitQuerySignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatal("private query fixture was not reached")
	}
}
func awaitQueryError(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case e := <-result:
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("private query did not finish")
		return nil
	}
}
