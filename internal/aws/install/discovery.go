// Package install owns AWS CLI discovery and the asynchronous installer. Callers
// supply one instance per daemon; tests supply isolated paths and executable files.
package install

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const Tool = "aws"
const BinEnv = "OTTO_AWS_BIN"
const pkgURL = "https://awscli.amazonaws.com/AWSCLIV2.pkg"

type Paths struct {
	DataDir, Home         string
	Env                   []string
	FixedBins, FixedBrews []string
}

func environment(env []string) []string {
	if env == nil {
		return os.Environ()
	}
	return env
}
func envValue(env []string, key string) (string, bool) {
	env = environment(env)
	for n := len(env) - 1; n >= 0; n-- {
		if strings.HasPrefix(env[n], key+"=") {
			return strings.TrimPrefix(env[n], key+"="), true
		}
	}
	return "", false
}
func withEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, v := range environment(env) {
		if !strings.HasPrefix(v, key+"=") {
			out = append(out, v)
		}
	}
	return append(out, key+"="+value)
}
func isFile(path string) bool { s, e := os.Stat(path); return e == nil && s.Mode().IsRegular() }
func firstFile(paths []string) *string {
	for _, p := range paths {
		if isFile(p) {
			v := p
			return &v
		}
	}
	return nil
}
func LocateInPath(name string, env []string) *string {
	path, ok := envValue(env, "PATH")
	if !ok {
		return nil
	}
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		p := filepath.Join(dir, name)
		if isFile(p) {
			return &p
		}
	}
	return nil
}
func Locate(p Paths) *string {
	if v, ok := envValue(p.Env, BinEnv); ok && utf8.ValidString(v) {
		v = strings.TrimSpace(v)
		if v != "" {
			if isFile(v) {
				return &v
			}
			return nil
		}
	}
	if found := LocateInPath(Tool, p.Env); found != nil {
		return found
	}
	fixed := p.FixedBins
	if fixed == nil {
		fixed = []string{"/opt/homebrew/bin/aws", "/usr/local/bin/aws"}
	}
	paths := append([]string{}, fixed...)
	if p.Home != "" {
		paths = append(paths, filepath.Join(p.Home, ".local/bin/aws"))
	}
	paths = append(paths, filepath.Join(p.DataDir, "bin/aws"))
	if p.Home != "" {
		paths = append(paths, filepath.Join(p.Home, "aws-cli/aws"))
	}
	return firstFile(paths)
}
func ParseVersion(text string) *string {
	for _, tok := range strings.Fields(text) {
		if strings.HasPrefix(tok, "aws-cli/") {
			v := strings.TrimPrefix(tok, "aws-cli/")
			return &v
		}
	}
	return nil
}
func Version(ctx context.Context, bin string, env []string) *string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resolved, err := ResolveProgram(bin, env)
	if err != nil {
		return nil
	}
	stdout, stderr, err := runOutput(ctx, resolved, []string{"--version"}, withEnv(env, "AWS_PAGER", ""))
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return nil
		}
	}
	return ParseVersion(lossy(stdout) + lossy(stderr))
}

type VersionCache struct {
	mu              sync.Mutex
	path            string
	mtime           time.Time
	hasMtime, valid bool
	version         string
}

func NewVersionCache() *VersionCache { return &VersionCache{} }
func (c *VersionCache) Get(ctx context.Context, bin string, env []string) *string {
	var mtime time.Time
	st, e := os.Stat(bin)
	has := e == nil
	if has {
		mtime = st.ModTime()
	}
	c.mu.Lock()
	if c.valid && has && c.hasMtime && bin == c.path && mtime.Equal(c.mtime) {
		v := c.version
		c.mu.Unlock()
		return &v
	}
	c.mu.Unlock()
	v := Version(ctx, bin, env)
	if v != nil {
		c.mu.Lock()
		c.path = bin
		c.mtime = mtime
		c.hasMtime = has
		c.valid = true
		c.version = *v
		c.mu.Unlock()
	}
	return v
}
func trimEnd(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) }
func lossy(raw []byte) string {
	var out strings.Builder
	for len(raw) > 0 {
		r, n := utf8.DecodeRune(raw)
		if r == utf8.RuneError && n == 1 {
			lead := raw[0]
			width := 1
			switch {
			case lead >= 0xc2 && lead <= 0xdf:
				width = 2
			case lead >= 0xe0 && lead <= 0xef:
				width = 3
			case lead >= 0xf0 && lead <= 0xf4:
				width = 4
			}
			take := 1
			for take < width && take < len(raw) {
				b := raw[take]
				valid := b >= 0x80 && b <= 0xbf
				if take == 1 {
					switch lead {
					case 0xe0:
						valid = b >= 0xa0 && b <= 0xbf
					case 0xed:
						valid = b >= 0x80 && b <= 0x9f
					case 0xf0:
						valid = b >= 0x90 && b <= 0xbf
					case 0xf4:
						valid = b >= 0x80 && b <= 0x8f
					}
				}
				if !valid {
					break
				}
				take++
			}
			out.WriteRune(utf8.RuneError)
			raw = raw[take:]
		} else {
			out.WriteRune(r)
			raw = raw[n:]
		}
	}
	return out.String()
}

// ResolveProgram resolves a bare executable before Cmd.Env is applied, using the
// supplied environment, then retain a leading ./ for an empty PATH component.
func ResolveProgram(program string, env []string) (string, error) {
	if strings.ContainsRune(program, os.PathSeparator) {
		return program, nil
	}
	path, ok := envValue(env, "PATH")
	if !ok {
		return "", syscall.ENOENT
	}
	denied := false
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		p := filepath.Join(dir, program)
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, syscall.EACCES) {
				denied = true
			}
			continue
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			denied = true
			continue
		}
		if !strings.ContainsRune(p, os.PathSeparator) {
			p = "." + string(os.PathSeparator) + p
		}
		return p, nil
	}
	if denied {
		return "", syscall.EACCES
	}
	return "", syscall.ENOENT
}

// runOutput keeps stdout and stderr separate, then concatenation is done by the
// caller just as Tokio Command::output does. Cancellation drops the output
// readers as well as killing the direct child; normal exits drain to EOF without
// an extra deadline or a process-group kill.
func runOutput(ctx context.Context, program string, args, env []string) ([]byte, []byte, error) {
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer outR.Close()
	defer outW.Close()
	errR, errW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer errR.Close()
	defer errW.Close()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = env
	cmd.Stdout = outW
	cmd.Stderr = errW
	if err = cmd.Start(); err != nil {
		return nil, nil, err
	}
	_ = outW.Close()
	_ = errW.Close()
	var stdout, stderr bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&stdout, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&stderr, errR) }()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	err = cmd.Wait()
	select {
	case <-done:
	case <-ctx.Done():
		_ = outR.Close()
		_ = errR.Close()
		<-done
	}
	return stdout.Bytes(), stderr.Bytes(), err
}
