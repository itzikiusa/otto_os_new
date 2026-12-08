package usage

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"otto/internal/transcript"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

//go:embed assets/server/config.xml
var serverConfig string

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}
func WriteServerConfig(dir string, port uint16) (string, error) {
	if err := os.MkdirAll(transcript.JoinPath(dir, "server"), 0755); err != nil {
		return "", internal("create server dir: ", err)
	}
	if err := os.MkdirAll(transcript.JoinPath(dir, "tmp"), 0755); err != nil {
		return "", internal("create tmp dir: ", err)
	}
	xml := strings.Replace(serverConfig, "<http_port>52116</http_port>", fmt.Sprintf("<http_port>%d</http_port>", port), 1)
	xml = strings.Replace(xml, "<path>/</path>", "<path>"+xmlEscape(dir+"/")+"</path>", 1)
	xml = strings.Replace(xml, "<tmp_path>/tmp/</tmp_path>", "<tmp_path>"+xmlEscape(dir+"/tmp/")+"</tmp_path>", 1)
	p := transcript.JoinPath(dir, "server/config.xml")
	if err := os.WriteFile(p, []byte(xml), 0644); err != nil {
		return "", internal("write config: ", err)
	}
	return p, nil
}
func EnsureDefaultMetadata(dir string) error {
	meta := transcript.JoinPath(dir, "metadata")
	sql := transcript.JoinPath(meta, "default.sql")
	if _, e := os.Stat(sql); e == nil {
		return nil
	}
	target, e := os.Readlink(transcript.JoinPath(meta, "default"))
	if e != nil {
		return nil
	}
	uuid := metadataFileName(target)
	if len([]byte(uuid)) != 36 || !utf8.ValidString(uuid) {
		slog.Warn("usage: default db link target not a uuid; skipping metadata synth")
		return nil
	}
	if e = os.WriteFile(sql, []byte("ATTACH DATABASE _ UUID '"+uuid+"'\nENGINE = Atomic\n"), 0644); e != nil {
		return internal("write default.sql: ", e)
	}
	return nil
}
func ParseStatusPID(text string) *uint32 {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "PID:"); ok {
			v, e := strconv.ParseUint(strings.TrimSpace(rest), 10, 32)
			if e == nil {
				n := uint32(v)
				return &n
			}
		}
	}
	return nil
}

// Reclaimer is retained for source compatibility only. Status PIDs are historical
// metadata and cannot reconstruct ownership of a native process.
type Reclaimer interface {
	Command(context.Context, uint32) (string, error)
	Signal(uint32, syscall.Signal) error
	Alive(uint32) bool
	Sleep(context.Context, time.Duration) error
}

// ReclaimDir never inspects or signals a status PID. Only an original spawned
// process lease can stop a server; a copied status file remains untouched.
func ReclaimDir(context.Context, string, Reclaimer) {}

func sleepSidecar(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// LocateClickHouse mirrors source fallback discovery. A nonexistent configured
// path is not authoritative; each returned candidate must be a regular file.
func LocateClickHouse(configured *string) (string, error) {
	file := func(p string) bool { s, e := os.Stat(p); return e == nil && s.Mode().IsRegular() }
	if configured != nil {
		p := strings.TrimSpace(*configured)
		if p != "" && file(p) {
			return p, nil
		}
	}
	if b, e := exec.Command("which", "clickhouse").Output(); e == nil {
		p := strings.TrimSpace(string(b))
		if file(p) {
			return p, nil
		}
	}
	candidates := []string{"/usr/local/bin/clickhouse", "/opt/homebrew/bin/clickhouse"}
	if h, e := os.UserHomeDir(); e == nil {
		for _, p := range []string{"clickhouse", ".local/bin/clickhouse", "Library/Application Support/Otto/bin/clickhouse"} {
			candidates = append(candidates, transcript.JoinPath(h, p))
		}
	}
	for _, p := range candidates {
		if file(p) {
			return p, nil
		}
	}
	return "", nil
}

// OSStarter owns only its spawned child. Prepare runs once; wakes only spawn.
type OSStarter struct{}

func (OSStarter) Prepare(ctx context.Context, dir string) error {
	if e := os.MkdirAll(dir, 0755); e != nil {
		return internal("create clickhouse dir: ", e)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return EnsureDefaultMetadata(dir)
}
func (OSStarter) Start(ctx context.Context, bin, dir string) (Process, string, error) {
	httpClient := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	var last error
	for attempt := 1; attempt <= 3; attempt++ {
		if e := ctx.Err(); e != nil {
			return nil, "", e
		}
		listener, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			return nil, "", internal("free clickhouse port: ", e)
		}
		port := uint16(listener.Addr().(*net.TCPAddr).Port)
		listener.Close()
		cfg, e := WriteServerConfig(dir, port)
		if e != nil {
			return nil, "", e
		}
		p, e := startOwnedSidecar(ctx, bin, dir, cfg)
		if e != nil {
			return nil, "", e
		}
		endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
		pingCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		ok := waitPing(pingCtx, httpClient, endpoint, p)
		cancel()
		if ok {
			if err := ctx.Err(); err != nil {
				_ = p.Stop(context.Background())
				return nil, "", err
			}
			return p, endpoint, nil
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		stopErr := p.Stop(stopCtx)
		cancel()
		if stopErr != nil {
			return nil, "", stopErr
		}
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		last = internal(fmt.Sprintf("clickhouse server failed to start: server did not answer /ping on port %d (attempt %d)", port, attempt), nil)
	}
	return nil, "", last
}
func waitPing(ctx context.Context, h *http.Client, endpoint string, p Process) bool {
	delay := 50 * time.Millisecond
	for {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/ping", nil)
		if e != nil {
			return false
		}
		resp, e := h.Do(req)
		if e == nil {
			b, err := io.ReadAll(io.LimitReader(resp.Body, 16))
			resp.Body.Close()
			if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 && strings.TrimSpace(string(b)) == "Ok." {
				return true
			}
		}
		if ctx.Err() != nil || !p.Alive() {
			return false
		}
		if sleepSidecar(ctx, delay) != nil {
			return false
		}
		delay *= 2
		if delay > 300*time.Millisecond {
			delay = 300 * time.Millisecond
		}
	}
}

func metadataFileName(path string) string {
	parts := strings.Split(path, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] == "" || parts[i] == "." {
			continue
		}
		if parts[i] == ".." {
			return ""
		}
		return parts[i]
	}
	return ""
}
