package ownedchild

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

func validStart() Start {
	return Start{Version: 1, DataDir: "/private/tmp/owned-profile", LogDir: "/private/tmp/owned-profile/logs", UIAssetDir: "/private/tmp/owned-ui", SQLWorkerPath: "/private/tmp/owned-sql", Desktop: Artifact{Path: "/private/tmp/desktop", SHA256: strings.Repeat("a", 64)}, Daemon: Artifact{Path: "/private/tmp/ottod", SHA256: strings.Repeat("b", 64)}, SocketPath: "/private/tmp/owned-peer/host.sock"}
}
func TestPrivateProtocolRoundTripAndActualBoundAddress(t *testing.T) {
	var b bytes.Buffer
	want := validStart()
	if err := WriteStart(&b, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadStart(&b)
	if err != nil || got != want {
		t.Fatalf("start %#v %v", got, err)
	}
	for _, addr := range []string{"127.0.0.1:49152", "[::1]:49152"} {
		b.Reset()
		if err = WriteReady(&b, Ready{Version: 1, Address: addr}); err != nil {
			t.Fatal(err)
		}
		r, e := ReadReady(&b)
		if e != nil || r.Address != addr {
			t.Fatalf("ready %#v %v", r, e)
		}
	}
}
func TestProtocolCannotAdvertiseUnboundForeignOrPayloadAuthority(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "0.0.0.0:7700", "example.com:7700", "127.0.0.1:65536", "http://127.0.0.1:7700"} {
		var b bytes.Buffer
		if WriteReady(&b, Ready{Version: 1, Address: addr}) == nil {
			t.Fatalf("accepted %s", addr)
		}
	}
	for _, raw := range []string{`{"version":1,"address":"127.0.0.1:42000","pid":123}`, `{"version":1,"version":2,"address":"127.0.0.1:42000"}`, `{"version":1,"address":"127.0.0.1:42000"} {}`} {
		var b bytes.Buffer
		_ = binary.Write(&b, binary.BigEndian, uint32(len(raw)))
		b.WriteString(raw)
		if _, err := ReadReady(&b); err == nil {
			t.Fatalf("accepted payload authority/ambiguous frame %s", raw)
		}
	}
}
func TestProtocolRejectsTruncatedOversizeAndUnsafeSelection(t *testing.T) {
	for _, raw := range [][]byte{{}, {0, 0, 0}, {0, 1, 0, 1}, {0, 0, 0, 4, '{'}} {
		if _, err := ReadStart(bytes.NewReader(raw)); err == nil {
			t.Fatalf("accepted %v", raw)
		}
	}
	for _, mutate := range []func(*Start){func(v *Start) { v.DataDir = "" }, func(v *Start) { v.Version = 2 }, func(v *Start) { v.SQLWorkerPath = "worker" }, func(v *Start) { v.Desktop.SHA256 = "" }, func(v *Start) { v.SocketPath = "relative" }, func(v *Start) { v.Port = 65536 }} {
		v := validStart()
		mutate(&v)
		var b bytes.Buffer
		if WriteStart(&b, v) == nil {
			t.Fatalf("accepted %#v", v)
		}
	}
}
func TestProtocolSelectorIsNotReceipt(t *testing.T) {
	var b bytes.Buffer
	if err := WriteStart(&b, validStart()); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"pid", "birth", "receipt", "token", "inspector"} {
		if strings.Contains(strings.ToLower(b.String()), `"`+word+`"`) {
			t.Fatal("authority serialized", word)
		}
	}
}
