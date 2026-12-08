package sessionmanager

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/meta"
	"otto/internal/sessionmodel"
)

func TestRegistryAgentUsesActualCommandUUIDModelAndResumesExactlyOnce(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	ticks := make(chan time.Time)
	m.options.statusTickSource = ticks
	m.options.Home = t.TempDir()
	m.options.DataDir = t.TempDir()
	// A fixture executable, never an installed agent CLI or a login shell.
	program := filepath.Join(t.TempDir(), "fixture-agent")
	// Publish the argv record after the routing record for this generation.
	script := `#!/bin/sh
set -e
printf '%s\n' "$OTTO_SESSION_ID" > "${HOME:?}/$1-session-env"
printf '%s\n' "$@" >> "$HOME/launch-args"
printf 'ready\n'
while IFS= read -r line; do :; done
`
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m.providers.Reload(map[string]meta.ProviderOverride{"fixture": {Cmd: program, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}, ModelArgs: []string{"--fixture-model", "{model}"}}})
	provider, model := "fixture", " chosen "
	s, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Model: &model, Meta: json.RawMessage(`{"model":"old","ui_control":{"enabled":true}}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != sessionmodel.Running {
		t.Fatalf("initial launch status=%s", s.Status)
	}
	if s.ProviderSessionID == nil || len(*s.ProviderSessionID) != 36 || (*s.ProviderSessionID)[14] != '4' {
		t.Fatalf("provider UUID=%v", s.ProviderSessionID)
	}
	var metadata map[string]any
	if err = json.Unmarshal(s.Meta, &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata["model"] != "chosen" || metadata["ui_control"] != nil {
		t.Fatalf("server-owned metadata=%s", s.Meta)
	}
	eventually(t, "fixture never received exact registry args", func() bool {
		b, _ := os.ReadFile(filepath.Join(m.options.Home, "launch-args"))
		return string(b) == "fresh\n"+*s.ProviderSessionID+"\n--fixture-model\nchosen\n"
	})
	requireRoutingEnv := func(phase string) {
		t.Helper()
		env, err := os.ReadFile(filepath.Join(m.options.Home, phase+"-session-env"))
		if err != nil || strings.TrimSpace(string(env)) != s.ID {
			t.Fatalf("%s session routing env=%q %v", phase, env, err)
		}
	}
	requireRoutingEnv("fresh")
	old := m.LiveHandle(s.ID)
	if old == nil {
		t.Fatal("initial launch did not publish a generation")
	}
	if err = m.Suspend(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	row, err := repo.Get(context.Background(), s.ID)
	if err != nil || row.Status != sessionmodel.Reconnectable || m.IsLive(s.ID) {
		t.Fatalf("suspended row=%+v %v", row, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	failures := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); failures <- m.EnsureLive(ctx, s.ID) }()
	}
	wg.Wait()
	close(failures)
	for e := range failures {
		if e != nil {
			t.Fatal(e)
		}
	}
	now := m.LiveHandle(s.ID)
	if now == nil || now == old || now.SpawnSeq() == old.SpawnSeq() {
		t.Fatal("resume did not publish a fresh generation")
	}
	eventually(t, "resume did not use the original provider UUID", func() bool {
		b, _ := os.ReadFile(filepath.Join(m.options.Home, "launch-args"))
		return string(b) == "fresh\n"+*s.ProviderSessionID+"\n--fixture-model\nchosen\nresume\n"+*s.ProviderSessionID+"\n--fixture-model\nchosen\n"
	})
	requireRoutingEnv("resume")
	// The actual observer may leave the initial Running state immediately.
	// Drive that real transition rather than racing it with the repository read.
	eventually(t, "resumed observer never entered working", func() bool {
		select {
		case ticks <- time.Now():
		default:
		}
		observed, readErr := repo.Get(ctx, s.ID)
		return readErr == nil && observed.Status == sessionmodel.Working
	})
	row, err = repo.Get(ctx, s.ID)
	if err != nil || row.Status != sessionmodel.Working || row.ProviderSessionID == nil || *row.ProviderSessionID != *s.ProviderSessionID {
		t.Fatalf("resumed row=%+v %v", row, err)
	}
}

func TestUnknownAgentProviderFailsWithoutFallbackOrPersistence(t *testing.T) {
	t.Parallel()
	m, repo, _, ws := fixture(t)
	provider := "not-configured"
	_, err := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, nil)
	requireAuthorityError(t, err, core.Invalid, "unknown provider 'not-configured'")
	rows, e := repo.ListByWorkspace(context.Background(), ws.ID)
	if e != nil || len(rows) != 0 || m.LiveCount() != 0 {
		t.Fatalf("unknown provider created %+v %v", rows, e)
	}
}

func TestRestartAdmissionPermanentlyClosedAndConnectionEnsureLiveDoesNotFakeSpawn(t *testing.T) {
	t.Parallel()
	m, _, _, ws := fixture(t)
	s := shell(t, m, ws, "while IFS= read -r line; do :; done")
	if err := m.KillSession(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureLive(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	if m.IsLive(s.ID) {
		t.Fatal("connection revival invented a command")
	}
	_, _, err := m.ShutdownForRestart(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	provider := "fixture-shell"
	_, err = m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: &provider}, nil)
	requireAuthorityError(t, err, core.Conflict, "the daemon is shutting down")
	// A later app-close sweep must not accidentally reopen a permanent shutdown.
	_, _ = m.ShutdownAll(context.Background())
	_, err = m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Connection, Provider: &provider}, nil)
	requireAuthorityError(t, err, core.Conflict, "the daemon is shutting down")
}
