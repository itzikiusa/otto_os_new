package nativebridge

import (
	"testing"

	"otto/internal/desktop/bridge"
)

func TestContextMetadataComesFromRegisteredViewAndIsNotCallerAuthority(t *testing.T) {
	host := newHost(bridge.Services{}, nil)
	main, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := host.contextFor(main)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Label != "main" || metadata.Owner != nil {
		t.Fatalf("main native metadata: %#v", metadata)
	}
	child, err := host.register(2, "otto-pane-main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	pane, err := host.contextFor(child)
	if err != nil {
		t.Fatal(err)
	}
	if pane.Label != "otto-pane-main" || pane.Owner == nil || *pane.Owner != "main" {
		t.Fatalf("pane native metadata: %#v", pane)
	}
	*pane.Owner = "forged"
	unchanged, err := host.contextFor(child)
	if err != nil {
		t.Fatal(err)
	}
	if *unchanged.Owner != "main" {
		t.Fatal("mutable metadata escaped native state")
	}
	host.revoke(child.ViewID, child.Generation)
	if _, err := host.contextFor(child); err == nil {
		t.Fatal("stale document returned context")
	}
}
