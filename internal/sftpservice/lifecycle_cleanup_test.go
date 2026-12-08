package sftpservice

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/sftpruntime"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Use New's default-owned-pool branch; only substitute the child-process runner.
func TestDefaultOwnedPoolCloseJoinsWorkCleanupAndRetiresTransport(t *testing.T) {
	f := setup(t)
	if err := f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	o := f.s.o
	o.Pool = nil
	var session *sftpruntime.Session
	var err error
	f.s, err = newService(o, func(po sftpruntime.PoolOptions) *sftpruntime.Pool {
		po.Session.Runner = f.runner
		po.Factory = func(so sftpruntime.Options) (*sftpruntime.Session, error) {
			var e error
			session, e = sftpruntime.NewSession(so)
			return session, e
		}
		return sftpruntime.NewPool(po)
	})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	var joined, cleaned atomic.Bool
	var calls atomic.Int32
	f.runner.fn = func(ctx context.Context, c sftpruntime.Command) (sftpruntime.Output, error) {
		calls.Add(1)
		switch {
		case strings.HasPrefix(string(c.Input), "put "):
			close(entered)
			<-ctx.Done()
			joined.Store(true)
			return sftpruntime.Output{}, ctx.Err()
		case strings.HasPrefix(string(c.Input), "rm "):
			if !joined.Load() {
				t.Error("cleanup ran before cancelled transfer joined")
			}
			deadline, ok := ctx.Deadline()
			if ctx.Err() != nil || !ok || time.Until(deadline) > 5*time.Second {
				t.Error("cleanup lacks live bounded context")
			}
			cleaned.Store(true)
		}
		return sftpruntime.Output{}, nil
	}
	local := filepath.Join(f.tmp, "source")
	if err := os.WriteFile(local, []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"direction": "upload", "local_path": local, "remote_path": "/dest"})
	w := req(t, f, "POST", "transfers", string(body))
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	<-entered
	if err := f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !joined.Load() || !cleaned.Load() {
		t.Fatal("default-owned pool Close did not join work and owned remote partial cleanup")
	}
	before := calls.Load()
	if err := session.Mkdir(context.Background(), "/late"); err == nil {
		t.Fatal("retired session admitted work")
	}
	req(t, f, "POST", "mkdir", `{"path":"/late"}`)
	if calls.Load() != before {
		t.Fatal("runner executed after Close")
	}
	if err := f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
