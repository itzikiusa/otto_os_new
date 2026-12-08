package browser

import (
	"context"
	"fmt"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const lightpandaLogCap int64 = 4 << 20

// DiscoveryPaths contains captured host inputs. Empty Home disables home
// candidates; explicit empty Env/FixedBins disable those search sources.
type DiscoveryPaths struct {
	Home      string
	Env       []string
	FixedBins []string
}

func fileExists(path string) bool {
	stat, e := os.Stat(path)
	return e == nil && stat.Mode().IsRegular()
}
func capturedPath(env []string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], "PATH=") {
			return env[i][5:], true
		}
	}
	return "", false
}
func executableInPath(name string, env []string) string {
	path, has := capturedPath(env)
	if !has {
		return ""
	}
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		if fileExists(candidate) && syscall.Access(candidate, 1) == nil {
			if !strings.ContainsRune(candidate, os.PathSeparator) {
				candidate = "." + string(os.PathSeparator) + candidate
			}
			return candidate
		}
	}
	return ""
}
func LocateLightpanda(configured *string, paths DiscoveryPaths) string {
	if configured != nil {
		if explicit := strings.TrimSpace(*configured); explicit != "" {
			if fileExists(explicit) {
				return explicit
			}
			return ""
		}
	}
	if found := executableInPath("lightpanda", paths.Env); found != "" {
		return found
	}
	fixed := paths.FixedBins
	if fixed == nil {
		fixed = []string{"/usr/local/bin/lightpanda", "/opt/homebrew/bin/lightpanda"}
	}
	candidates := append([]string(nil), fixed...)
	if paths.Home != "" {
		candidates = append(candidates, filepath.Join(paths.Home, ".local/bin/lightpanda"), filepath.Join(paths.Home, "Library/Application Support/Otto/bin/lightpanda"))
	}
	for _, p := range candidates {
		if fileExists(p) {
			return p
		}
	}
	return ""
}
func openLightpandaLog(path string) (*os.File, error) {
	if stat, e := os.Stat(path); e == nil && stat.Size() > lightpandaLogCap {
		_ = os.Rename(path, path+".1")
	}
	file, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		return nil, e
	}
	_, _ = fmt.Fprintf(file, "--- otto: lightpanda starting at %s ---\n", time.Now().UTC().Format(time.RFC3339Nano))
	return file, nil
}
func copyTruncateLightpandaLog(path string, cap int64) (bool, error) {
	stat, e := os.Stat(path)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if stat.Size() <= cap {
		return false, nil
	}
	input, e := os.Open(path)
	if e != nil {
		return false, e
	}
	defer input.Close()
	output, e := os.OpenFile(path+".1", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if e != nil {
		return false, e
	}
	_, copyErr := io.Copy(output, input)
	closeErr := output.Close()
	if copyErr != nil {
		return false, copyErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	live, e := os.OpenFile(path, os.O_WRONLY, 0600)
	if e != nil {
		return false, e
	}
	defer live.Close()
	if e = live.Truncate(0); e != nil {
		return false, e
	}
	return true, nil
}

type lightpandaChild struct {
	cmd  *exec.Cmd
	done <-chan struct{}
}
type LightpandaProcess struct {
	port            uint16
	binary, dataDir string
	env             []string
	mu              sync.Mutex
	child           *lightpandaChild
	ctx             context.Context
	cancel          context.CancelFunc
	wg              sync.WaitGroup
	once            sync.Once
}

func spawnLightpanda(binary, dataDir string, port uint16, env []string) (*lightpandaChild, error) {
	log, e := openLightpandaLog(filepath.Join(dataDir, "lightpanda.log"))
	if e != nil {
		return nil, &EngineError{Kind: Unavailable, Message: "open lightpanda log: " + e.Error()}
	}
	defer log.Close()
	resolved := binary
	if !strings.ContainsRune(binary, os.PathSeparator) {
		resolved = executableInPath(binary, env)
		if resolved == "" {
			return nil, &EngineError{Kind: Unavailable, Message: "spawn lightpanda: executable not found in captured PATH"}
		}
	}
	cmd := exec.Command(resolved, "serve", "--host", "127.0.0.1", "--port", fmt.Sprint(port))
	cmd.Env = append([]string{}, env...)
	cmd.Stdin = nil
	cmd.Stdout = log
	cmd.Stderr = log
	if e = cmd.Start(); e != nil {
		return nil, &EngineError{Kind: Unavailable, Message: "spawn lightpanda: " + e.Error()}
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return &lightpandaChild{cmd, done}, nil
}
func waitLightpandaReady(parent context.Context, port uint16, budget time.Duration) bool {
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	address := net.JoinHostPort("127.0.0.1", fmt.Sprint(port))
	for {
		if ctx.Err() != nil {
			return false
		}
		dialCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		tcp, e := (&net.Dialer{}).DialContext(dialCtx, "tcp", address)
		if e == nil {
			tcp.Close()
			conn, resp, err := (&websocket.Dialer{Proxy: nil, HandshakeTimeout: 2 * time.Second}).DialContext(dialCtx, "ws://"+address, http.Header{})
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			if err == nil {
				conn.Close()
				stop()
				return true
			}
		}
		stop()
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}
func StartLightpanda(parent context.Context, binary, dataDir string, env []string) (*LightpandaProcess, error) {
	if parent.Err() != nil {
		return nil, context.Cause(parent)
	}
	if env == nil {
		return nil, &EngineError{Kind: Unavailable, Message: "captured process environment is required"}
	}
	if e := os.MkdirAll(dataDir, 0700); e != nil {
		return nil, &EngineError{Kind: Unavailable, Message: "create lightpanda data dir: " + e.Error()}
	}
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, &EngineError{Kind: Unavailable, Message: "pick port: " + e.Error()}
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	child, e := spawnLightpanda(binary, dataDir, port, env)
	if e != nil {
		return nil, e
	}
	if !waitLightpandaReady(parent, port, 20*time.Second) {
		_ = child.cmd.Process.Kill()
		<-child.done
		if parent.Err() != nil {
			return nil, context.Cause(parent)
		}
		return nil, &EngineError{Kind: Unavailable, Message: fmt.Sprintf("lightpanda did not open port %d in time", port)}
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &LightpandaProcess{port: port, binary: binary, dataDir: dataDir, env: append([]string{}, env...), child: child, ctx: ctx, cancel: cancel}
	p.wg.Add(2)
	go p.supervise()
	go p.rotate()
	return p, nil
}
func (p *LightpandaProcess) CDPURL() string { return fmt.Sprintf("ws://127.0.0.1:%d", p.port) }
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func (p *LightpandaProcess) supervise() {
	defer p.wg.Done()
	backoff := 500 * time.Millisecond
	for {
		p.mu.Lock()
		child := p.child
		p.mu.Unlock()
		if child != nil {
			select {
			case <-p.ctx.Done():
				return
			case <-child.done:
			}
			if !pause(p.ctx, backoff) {
				return
			}
		}
		if p.ctx.Err() != nil {
			return
		}
		next, e := spawnLightpanda(p.binary, p.dataDir, p.port, p.env)
		if e != nil {
			backoff = min(backoff*2, 30*time.Second)
			if !pause(p.ctx, backoff) {
				return
			}
			continue
		}
		p.mu.Lock()
		if p.ctx.Err() != nil {
			p.mu.Unlock()
			next.cmd.Process.Kill()
			<-next.done
			return
		}
		p.child = next
		p.mu.Unlock()
		if waitLightpandaReady(p.ctx, p.port, 20*time.Second) {
			backoff = 500 * time.Millisecond
			continue
		}
		p.mu.Lock()
		if p.child == next {
			p.child = nil
		}
		p.mu.Unlock()
		next.cmd.Process.Kill()
		// This supervisor detached the captured child, so Close cannot reap it
		// through p.child. Retain ownership until Wait finishes even on shutdown.
		<-next.done
		backoff = min(backoff*2, 30*time.Second)
		if !pause(p.ctx, backoff) {
			return
		}
	}
}
func (p *LightpandaProcess) rotate() {
	defer p.wg.Done()
	tick := time.NewTicker(600 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-tick.C:
			_, _ = copyTruncateLightpandaLog(filepath.Join(p.dataDir, "lightpanda.log"), lightpandaLogCap)
		}
	}
}
func (p *LightpandaProcess) Close() error {
	p.once.Do(func() {
		p.cancel()
		p.mu.Lock()
		child := p.child
		p.child = nil
		p.mu.Unlock()
		if child != nil {
			_ = child.cmd.Process.Signal(syscall.SIGTERM)
			timer := time.NewTimer(5 * time.Second)
			select {
			case <-child.done:
				timer.Stop()
			case <-timer.C:
				_ = child.cmd.Process.Kill()
				<-child.done
			}
		}
		p.wg.Wait()
	})
	return nil
}
