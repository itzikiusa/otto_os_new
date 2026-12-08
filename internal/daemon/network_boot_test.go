package daemon

import (
	"context"
	"otto/internal/state"
	"strings"
	"testing"
	"time"
)

func TestServerOptionalNetworkMalformedSettingFailsBeforeReady(t *testing.T) {
	cfg := testConfig(t)
	db, e := state.Open(context.Background(), cfg.DBPath())
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Writer.Exec(`INSERT INTO settings(key,value_json)VALUES('network_listener','{')`)
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	s, e := NewWithOptions(cfg, privateFixtureBootOptions(t))
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("owned server did not join")
		}
	}()
	select {
	case e := <-done:
		done <- e
		if e == nil || !strings.Contains(e.Error(), "read network_listener setting:") {
			t.Fatal("source fatal setting failure absent", e)
		}
	case <-s.Ready():
		t.Fatal("server exposed HTTP despite malformed optional network setting")
	case <-time.After(12 * time.Second):
		t.Fatal("boot did not settle")
	}
}
