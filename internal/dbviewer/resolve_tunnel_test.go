package dbviewer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/dbdrivers/model"
	"otto/internal/sshplan"
	"otto/internal/sshruntime"
)

type localTunnelProcess struct {
	once     sync.Once
	done     chan struct{}
	listener net.Listener
}

func (p *localTunnelProcess) Wait() error { <-p.done; return nil }
func (p *localTunnelProcess) Kill() error {
	p.once.Do(func() { p.listener.Close(); close(p.done) })
	return nil
}
func TestResolvedTunnelUsesNativeRuntimeOwnBindProofAndOriginalEndpoint(t *testing.T) {
	for _, engine := range []model.Engine{model.Redis, model.Mongodb} {
		t.Run(string(engine), func(t *testing.T) {
			s, _, c, _ := resolutionFixture(t)
			ctx := context.Background()
			var argv []string
			var child *localTunnelProcess
			options := sshruntime.Options{ReadyTimeout: time.Second, PollInterval: time.Millisecond, Starter: sshruntime.StarterFunc(func(_ context.Context, command sshplan.CommandSpec, stderr io.Writer) (sshruntime.Process, error) {
				argv = append([]string{}, command.Args...)
				var bind string
				for i, a := range argv {
					if a == "-L" || a == "-D" {
						parts := strings.Split(argv[i+1], ":")
						bind = strings.Join(parts[:2], ":")
						break
					}
				}
				listener, e := net.Listen("tcp", bind)
				if e != nil {
					return nil, e
				}
				child = &localTunnelProcess{done: make(chan struct{}), listener: listener}
				t.Cleanup(func() { child.Kill() })
				_, port, e := net.SplitHostPort(listener.Addr().String())
				if e != nil {
					return nil, e
				}
				fmt.Fprintf(stderr, "debug1: Local forwarding listening on 127.0.0.1 port %s.\n", port)
				return child, nil
			})}
			s.tunnels = newTunnelCache(nativeTunnelOpener(options), time.Now)
			params := `{"host":"native.fixture.invalid","port":6380,"conn_string":"mongodb+srv://native.fixture.invalid/app","ssh":{"host":"jump.fixture.invalid","port":22,"user":"fixture"},"__read_only_execution":true,"__access_scope":"caller-forged"}`
			_, e := s.pool.Writer.Exec(`UPDATE connections SET kind=?,params_json=? WHERE id=?`, string(engine), params, c.ID)
			mustOK(t, e)
			r := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", false))
			if child == nil || !r.tunnel.tunnel().IsAlive() {
				t.Fatal("native shared runtime not invoked")
			}
			port, _ := strconv.Atoi(strings.Split(child.listener.Addr().String(), ":")[1])
			if engine == model.Redis {
				if r.config.Host != "127.0.0.1" || r.config.Port != uint16(port) || string(r.config.Params["__tunnel_host"]) != `"native.fixture.invalid"` || string(r.config.Params["__tunnel_port"]) != "6380" || !containsArg(argv, "-L") {
					t.Fatal("forward endpoint/source TLS identity not retained")
				}
			} else {
				if r.config.Host != "native.fixture.invalid" || r.config.Port != 6380 || string(r.config.Params["__socks_port"]) != strconv.Itoa(port) || !containsArg(argv, "-D") {
					t.Fatal("Mongo endpoint/SNI rewritten instead of SOCKS")
				}
				var uri string
				mustOK(t, json.Unmarshal(r.config.Params["conn_string"], &uri))
				if uri != "mongodb+srv://native.fixture.invalid/app" {
					t.Fatal("Mongo URI rewritten")
				}
			}
			if r.config.Params["__read_only_execution"] != nil || r.config.Params["__access_scope"] != nil {
				t.Fatal("caller forged server-derived authority")
			}
			mustOK(t, s.CloseConnection(ctx, c.ID))
			if !r.tunnel.tunnel().IsAlive() {
				t.Fatal("connection close killed borrowed generation")
			}
			r.release()
			select {
			case <-child.done:
			case <-time.After(time.Second):
				t.Fatal("retired tunnel process not reaped after final lease")
			}
		})
	}
}
func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}
