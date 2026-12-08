package redis

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
)

func TestWatchKeysPipelinesOnlyBoundedPreviews(t *testing.T) {
	keys := []string{"session:string", "session:gone", "session:hash", "session:large", "session:json", "session:changed", "session:string"}
	cfg, peer := engineFixtureWithOverride(t, func(cmd []string) (string, bool) {
		switch cmd[0] {
		case "SCAN":
			reply := fmt.Sprintf("*2\r\n%s*%d\r\n", bulk("0"), len(keys))
			for _, key := range keys {
				reply += bulk(key)
			}
			return reply, true
		case "TYPE":
			return "+" + map[string]string{
				"session:string": "string", "session:gone": "none", "session:hash": "hash",
				"session:large": "list", "session:json": "ReJSON-RL", "session:changed": "string",
			}[cmd[1]] + "\r\n", true
		case "TTL":
			if cmd[1] == "session:gone" {
				return ":-2\r\n", true
			}
			return ":30\r\n", true
		case "MEMORY":
			if cmd[2] == "session:hash" || cmd[2] == "session:json" {
				return "-NOPERM fixture\r\n", true
			}
			return ":900000\r\n", true
		case "GETRANGE":
			if cmd[1] == "session:changed" {
				return "-WRONGTYPE fixture\r\n", true
			}
			return bulk("bounded string"), true
		case "HSCAN":
			return "*2\r\n" + bulk("15") + "*2\r\n" + bulk("name") + bulk("otto"), true
		}
		return "", false
	})
	drv := testDriver(t)
	t.Cleanup(func() { drv.Close(context.Background(), cfg.CacheKey()) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := drv.WatchKeys(ctx, cfg, model.ParseNodePath("kdb:3"), "session:", len(keys))
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{
		{"session:string", "string", "bounded string", int64(30)},
		{"session:hash", "hash", map[string]any{"name": "otto"}, int64(30)},
		{"session:large", "list", "(900000 bytes, too large to preview)", int64(30)},
		{"session:json", "ReJSON-RL", "(size unknown, not previewed)", int64(30)},
		{"session:changed", "string", nil, int64(30)},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got %#v, want %#v", rows, want)
	}

	peer.mu.Lock()
	defer peer.mu.Unlock()
	var gotCommands []string
	for _, cmd := range peer.seen {
		switch cmd[0] {
		case "SCAN", "MEMORY", "GETRANGE", "HSCAN", "LRANGE", "JSON.GET":
			gotCommands = append(gotCommands, strings.Join(cmd, " "))
		}
	}
	wantCommands := []string{"SCAN 0 MATCH session:* COUNT 500"}
	for _, key := range keys[:len(keys)-1] {
		wantCommands = append(wantCommands, "MEMORY USAGE "+key+" SAMPLES 5")
	}
	wantCommands = append(wantCommands, "GETRANGE session:string 0 16383", "HSCAN session:hash 0 COUNT 50", "GETRANGE session:changed 0 16383")
	if !reflect.DeepEqual(gotCommands, wantCommands) {
		t.Fatalf("got commands %v, want %v", gotCommands, wantCommands)
	}
}

func TestWatchPattern(t *testing.T) {
	for input, want := range map[string]string{
		" session: ": "session:*", "session:*:route": "session:*:route",
		"user:?": "user:?", "a\\b": "a\\\\b*", "ends]": "ends\\]*",
	} {
		if got := watchPattern(input); got != want {
			t.Errorf("watchPattern(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestWatchSparseScanStopsAfterSixteenRounds(t *testing.T) {
	cfg, peer := engineFixtureWithOverride(t, func(cmd []string) (string, bool) {
		if cmd[0] == "SCAN" {
			return "*2\r\n" + bulk("1") + "*0\r\n", true
		}
		return "", false
	})
	drv := testDriver(t)
	t.Cleanup(func() { drv.Close(context.Background(), cfg.CacheKey()) })
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := drv.WatchKeys(ctx, cfg, model.ParseNodePath("kdb:3"), "x*:*", 50)
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows %#v, err %v", rows, err)
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	var scans int
	for _, cmd := range peer.seen {
		if cmd[0] == "SCAN" {
			scans++
		}
	}
	if scans != 16 {
		t.Fatalf("got %d SCAN rounds, want 16", scans)
	}
}
