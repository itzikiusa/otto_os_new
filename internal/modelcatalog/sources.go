package modelcatalog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"otto/internal/netguard"
	"otto/internal/rustutf8"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func statusDisplay(code int) string {
	reason := http.StatusText(code)
	switch code {
	case 413:
		reason = "Payload Too Large"
	case 414:
		reason = "URI Too Long"
	case 416:
		reason = "Range Not Satisfiable"
	}
	if reason == "" {
		reason = "<unknown status code>"
	}
	return strconv.Itoa(code) + " " + reason
}
func fetchText(ctx context.Context, url string) (string, error) {
	if e := netguard.CheckURL(ctx, url); e != nil {
		return "", e
	}
	client := netguard.NewClient()
	client.Timeout = FetchTimeout
	defer client.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if e != nil {
		return "", e
	}
	req.Header.Set("User-Agent", "otto-model-catalog")
	resp, e := client.Do(req)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("%s: HTTP %s", url, statusDisplay(resp.StatusCode))
	}
	raw, e := io.ReadAll(resp.Body)
	if e != nil {
		return "", e
	}
	return decodeResponseText(raw, resp.Header.Get("Content-Type")), nil
}
func probeAGY(ctx context.Context, env []string) ([]Pair, error) {
	program, e := probeProgram(env)
	if e != nil {
		return nil, fmt.Errorf("agy models: %w", e)
	}
	cmd := exec.CommandContext(ctx, program, "models")
	cmd.Args[0] = "agy"
	if env == nil {
		env = os.Environ()
	}
	cmd.Env = append(append([]string{}, env...), "TERM=dumb")
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Start(); e != nil {
		return nil, fmt.Errorf("agy models: %w", e)
	}
	e = cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if e != nil {
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			return nil, fmt.Errorf("agy models: exit %s", "exit status: "+strconv.Itoa(cmd.ProcessState.ExitCode()))
		}
		return nil, fmt.Errorf("agy models: %w", e)
	}
	out := ParseAGYOutput(rustutf8.Lossy(stdout.Bytes()))
	if len(out) == 0 {
		return nil, errors.New("agy models: no ids in output")
	}
	return out, nil
}

func probeProgram(env []string) (string, error) {
	if env == nil {
		return exec.LookPath("agy")
	}
	path := ""
	for _, item := range env {
		if v, ok := strings.CutPrefix(item, "PATH="); ok {
			path = v
		}
	}
	if path == "" {
		return "", exec.ErrNotFound
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		p := dir + string(filepath.Separator) + "agy"
		st, e := os.Stat(p)
		if e == nil && !st.IsDir() && st.Mode().Perm()&0111 != 0 {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}
func decodeResponseText(raw []byte, contentType string) string {
	if bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) {
		return rustutf8.Lossy(raw[3:])
	}
	if bytes.HasPrefix(raw, []byte{0xff, 0xfe}) {
		v, _, _ := transform.Bytes(unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder(), raw[2:])
		return string(v)
	}
	if bytes.HasPrefix(raw, []byte{0xfe, 0xff}) {
		v, _, _ := transform.Bytes(unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder(), raw[2:])
		return string(v)
	}
	_, params, _ := mime.ParseMediaType(contentType)
	label := params["charset"]
	if e, name := charset.Lookup(label); e != nil && name != "utf-8" {
		v, _, _ := transform.Bytes(e.NewDecoder(), raw)
		return string(v)
	}
	return rustutf8.Lossy(raw)
}
