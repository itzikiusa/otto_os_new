package usage

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type installerFixture struct {
	exit  bool
	write bool
}

func (i installerFixture) Install(_ context.Context, dir string) (InstallOutput, error) {
	if i.write {
		if err := os.WriteFile(filepath.Join(dir, "clickhouse"), []byte("private non-executed fixture"), 0700); err != nil {
			return InstallOutput{}, err
		}
	}
	return InstallOutput{Success: i.exit, Stderr: []byte("fixture failed")}, nil
}
func TestSourceInstallAdoptsProducedBinaryAndPreservesUnrelatedPATH(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	dir := t.TempDir()
	local := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(local, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(local, "clickhouse")
	if err := os.WriteFile(link, []byte("unrelated user executable"), 0700); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) }))
	s := &fixtureStarter{url: ch.endpoint}
	cfg := DefaultConfig()
	cfg.Enabled = false
	e := StartEngine(ctx, cfg, dir, EngineOptions{Locate: func(p *string) (string, error) {
		if p != nil {
			return *p, nil
		}
		return "", nil
	}, ClickHouse: ClickHouseOptions{Starter: s}, Installer: &InstallOptions{Runner: installerFixture{exit: false, write: true}, Home: func() (string, error) { return home, nil }, Logger: logger}})
	defer e.Close()
	ready, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_ = e.WaitReady(ready)
	bin, err := e.InstallClickHouse(ctx)
	if err != nil || bin != filepath.Join(dir, "bin/clickhouse") || !e.Config().Enabled || *e.Config().ClickHousePath != bin || !e.Available() {
		t.Fatal(bin, err, e.Config())
	}
	if b, err := os.ReadFile(link); err != nil || string(b) != "unrelated user executable" || !strings.Contains(logs.String(), "preserving existing PATH entry") {
		t.Fatal(string(b), err, logs.String())
	}
}
func TestSourceInstallerFailureWithoutBinary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := &Engine{ctx: ctx, dir: t.TempDir(), options: EngineOptions{Installer: &InstallOptions{Runner: installerFixture{exit: false}, Home: func() (string, error) { return t.TempDir(), nil }}}}
	if _, err := e.InstallClickHouse(ctx); err == nil || !strings.Contains(err.Error(), "clickhouse install failed: fixture failed") {
		t.Fatal(err)
	}
}
