//go:build (darwin || linux) && cgo

package pty

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRealPTYMirrorSnapshotHistoryResizeAndLiveHandover(t *testing.T) {
	h := fixture(t, `stty -echo; i=1; while [ $i -le 50 ]; do printf 'LINE_%04d\n' "$i"; i=$((i+1)); done; printf 'READY\n'; while IFS= read -r line; do printf 'GOT:%s\n' "$line"; done`, 80, 24)
	waitTail(t, h, "READY")
	replay := h.SnapshotAndSubscribe(4000)
	defer replay.Output.Close()
	if !strings.Contains(string(replay.Data), "LINE_0001") || strings.Count(string(replay.Data), "LINE_0050") != 1 {
		t.Fatalf("wrong real PTY replay: %q", replay.Data)
	}
	if replay.Cols != 80 || replay.Rows != 24 {
		t.Fatal(replay.Cols, replay.Rows)
	}
	if err := h.Write([]byte("after-replay\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var out strings.Builder
	for !strings.Contains(out.String(), "GOT:after-replay") {
		chunk, err := replay.Output.Recv(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(chunk)
	}
	if strings.Contains(out.String(), "LINE_0001") {
		t.Fatal("snapshot history repeated in live output")
	}
	if err := h.Resize(40, 10); err != nil {
		t.Fatal(err)
	}
	if cols, rows := h.Capture().Size(); cols != 40 || rows != 10 {
		t.Fatal("mirror not resized", cols, rows)
	}
	rows, cols := h.ScreenSize()
	if rows != 10 || cols != 40 {
		t.Fatal("screen row/column order differs from source", rows, cols)
	}
	if len(h.ScreenRows()) != 10 {
		t.Fatal("wrong visible row count")
	}
}
