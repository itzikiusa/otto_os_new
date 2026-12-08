package channels

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/channelmodel"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
)

func TestConversationBindingPublicationFailureNeverMapsOrSubmitsCreatedAgent(t *testing.T) {
	b, r, s := bridgeFixture(t)
	home := t.TempDir()
	program := filepath.Join(t.TempDir(), "synthetic-binding-publication")
	if e := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'READY\\n'\nwhile IFS= read -r line; do :; done\n"), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"claude": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{})
	b.manager = sessionmanager.New(r, nil, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	defer b.manager.ShutdownAll(context.Background())
	if _, e := s.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='w'", home); e != nil {
		t.Fatal(e)
	}
	thread := "10.000001"
	msg := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, Text: "followup", InboundMessageID: "10.000004"}
	key := bridgeConversation(channelmodel.Slack, msg)
	original := bridgeRow(t, r, "authority", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	if _, e := b.seedConversationBinding(context.Background(), key, original.ID, true); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Writer.Exec(`CREATE TRIGGER fail_channel_binding_publication BEFORE INSERT ON channel_conversation_bindings BEGIN SELECT RAISE(FAIL,'synthetic binding publication failure');END`); e != nil {
		t.Fatal(e)
	}
	adapter := &recoveryHistoryAdapter{history: "human root\nbot answer\nother human"}
	id, _, e := b.createConversationSession(context.Background(), channelmodel.Integration{PreferredCLI: "claude"}, adapter, msg)
	if e == nil || id != "" || adapter.reads != 1 {
		t.Fatal("failed publication pretended session was ready", id, e, adapter.reads)
	}
	b.mu.Lock()
	cached := b.sessions[key]
	b.mu.Unlock()
	if cached != "" || b.manager.LiveCount() != 0 {
		t.Fatal("unpublished empty agent leaked authority/process", cached, b.manager.LiveCount())
	}
	binding, e := b.conversationBinding(context.Background(), key)
	if e != nil || binding == nil || binding.SessionID != original.ID || !binding.Detached {
		t.Fatal("failed publication replaced previous durable authority", binding, e)
	}
}

func TestConversationBindingNewKeepsDetachedOriginalLiveAcrossBridgeRestart(t *testing.T) {
	b, r, s := bridgeFixture(t)
	home := t.TempDir()
	program := filepath.Join(t.TempDir(), "synthetic-binding-new")
	if e := os.WriteFile(program, []byte("#!/bin/sh\nprintf 'READY\\n'\nwhile IFS= read -r line; do :; done\n"), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"claude": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{})
	b.manager = sessionmanager.New(r, nil, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	defer b.manager.ShutdownAll(context.Background())
	if _, e := s.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='w'", home); e != nil {
		t.Fatal(e)
	}
	thread := "10.000001"
	msg := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, Text: "root", InboundMessageID: thread}
	key := bridgeConversation(channelmodel.Slack, msg)
	adapter := &recoveryHistoryAdapter{}
	id, _, e := b.createConversationSession(context.Background(), channelmodel.Integration{PreferredCLI: "claude"}, adapter, msg)
	if e != nil {
		t.Fatal(e)
	}
	original := b.manager.LiveHandle(id)
	if original == nil || original.HasExited() {
		t.Fatal("fixture original not live")
	}
	if !b.handleCommand(context.Background(), adapter, msg, "/new") {
		t.Fatal("new command not consumed")
	}
	if original.HasExited() {
		t.Fatal("new command killed original")
	}
	b2, e := NewBridge(context.Background(), BridgeOptions{Store: s, Manager: b.manager, RootUserID: "root", Mirror: &staleLookupMirror{}, Admission: NewInboundAdmission(), Health: NewListenerHealth()})
	if e != nil {
		t.Fatal(e)
	}
	defer b2.Close()
	if got, e := b2.lookupSessionChecked(context.Background(), key); e != nil || got != "" {
		t.Fatal("restart resumed detached original or tried to retire it", got, e)
	}
	if original.HasExited() {
		t.Fatal("restart killed detached original")
	}
	binding, e := b2.conversationBinding(context.Background(), key)
	if e != nil || binding == nil || !binding.Detached || binding.SessionID != id {
		t.Fatal("new detachment not durable", binding, e)
	}
}
