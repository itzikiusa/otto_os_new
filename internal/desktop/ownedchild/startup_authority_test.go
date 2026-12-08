package ownedchild

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStartupAuthorityCannotComeFromJSONOrAnOrdinaryContext(t *testing.T) {
	if authority, err := StartupAuthority(context.Background()); err == nil || authority != nil {
		t.Fatal("ordinary context minted inherited-control authority")
	}
	var zero ControlAuthority
	if err := zero.Validate(context.Background(), StartupClaim{}); err == nil {
		t.Fatal("zero authority granted startup")
	}
}

func TestGenericServeCannotMintFirstActivationControlAuthority(t *testing.T) {
	parent, child := net.Pipe()
	defer parent.Close()
	defer child.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := validStart()
	request.Adoption = &StartupClaim{Version: 1, Generation: strings.Repeat("a", 64), PreparedSHA256: strings.Repeat("b", 64), ActivationID: strings.Repeat("c", 64), ProfileDirectory: request.DataDir, Device: 1, Inode: 2, TargetAPIOrigin: "http://127.0.0.1:17700"}
	var entered atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, child, func(context.Context, Start, func(string) error) error { entered.Store(true); return nil })
	}()
	if err := WriteStart(parent, request); err != nil {
		cancel()
		_ = parent.Close()
		<-done
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("generic transport accepted first-activation metadata")
	}
	if entered.Load() {
		t.Fatal("generic Serve reached profile body without original FD3/4 authority")
	}
}
