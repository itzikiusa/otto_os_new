package k8s

import (
	"context"
	"testing"
)

func TestSourceForwardAliveAndSharedLossyUTF8(t *testing.T) {
	if got := LossyUTF8([]byte{0xe2, 0x82}); got != "�" {
		t.Fatal(got)
	}
	if got := LossyUTF8([]byte{0xff, 0xff}); got != "��" {
		t.Fatal(got)
	}
	k, options := privateForwardConfig(t)
	f, e := SpawnForward(context.Background(), k, ForwardTarget{Namespace: "shop", Pod: "api", Port: 8080}, options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = f.Close() })
	if !f.Alive() {
		t.Fatal("just spawned child exited")
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	if f.Alive() {
		t.Fatal("closed child alive")
	}
}
