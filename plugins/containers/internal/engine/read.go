// Package engine implements bounded read-only requests to a host-selected Docker socket.
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	apiPrefix = "/v1.47"
	maxJSON   = 16 * 1024 * 1024
)

type request struct {
	Operation  string  `json:"operation"`
	Socket     string  `json:"socket"`
	ID         string  `json:"id"`
	All        bool    `json:"all"`
	Tail       *uint32 `json:"tail"`
	Since      *int64  `json:"since"`
	Timestamps bool    `json:"timestamps"`
}

// Reader serves sequential requests from the worker pipe. Its single socket
// pool is replaced when the host selects another engine or its inode changes.
type Reader struct {
	socket string
	file   os.FileInfo
	client *http.Client
}

func (r *Reader) Handle(ctx context.Context, payload json.RawMessage) (any, error) {
	var req request
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, errors.New("invalid Containers worker input")
	}
	var path string
	switch req.Operation {
	case "list":
		path = apiPrefix + "/containers/json?all=" + strconv.FormatBool(req.All)
	case "networks":
		path = apiPrefix + "/networks"
	case "stats", "logs":
		if !validID(req.ID) {
			return nil, errors.New("invalid container id")
		}
		if req.Since != nil && *req.Since < 0 {
			return nil, errors.New("invalid log timestamp")
		}
		id := strings.ReplaceAll(url.PathEscape(req.ID), ":", "%3A")
		if req.Operation == "stats" {
			path = apiPrefix + "/containers/" + id + "/stats?stream=false"
		} else {
			path = logPath(id, req)
		}
	default:
		return nil, errors.New("unsupported Containers worker operation")
	}
	client, err := r.forSocket(req.Socket)
	if err != nil {
		return nil, err
	}
	if req.Operation == "logs" {
		response, err := getDocker(ctx, client, path)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		return readLogs(req, response.Body, maxLogScan)
	}
	body, err := readDocker(ctx, client, path)
	if err != nil {
		return nil, err
	}
	switch req.Operation {
	case "stats":
		return parseStats(req.ID, body)
	case "networks":
		// Preserve the engine's successful array for the host's existing
		// NetworkSummary mapping, including Docker and Podman defaults.
		raw := bytes.Trim(body, " \t\r\n")
		if len(raw) == 0 || raw[0] != '[' || !utf8.Valid(raw) || !json.Valid(raw) {
			return nil, errors.New("invalid Docker network list response")
		}
		return json.RawMessage(raw), nil
	default:
		return parseList(body)
	}
}

func (r *Reader) forSocket(socket string) (*http.Client, error) {
	if !filepath.IsAbs(socket) {
		return nil, errors.New("Containers worker requires an absolute Unix socket path")
	}
	file, err := os.Stat(socket)
	if err != nil || file.Mode()&os.ModeSocket == 0 {
		return nil, errors.New("Containers Unix socket is unavailable")
	}
	if r.client != nil && r.socket == socket && os.SameFile(r.file, file) {
		return r.client, nil
	}
	if r.client != nil {
		r.client.CloseIdleConnections()
	}
	dialer := &net.Dialer{Timeout: 2500 * time.Millisecond}
	r.client = &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
			DisableCompression:     true,
			MaxIdleConns:           1,
			MaxConnsPerHost:        1,
			IdleConnTimeout:        time.Minute,
			MaxResponseHeaderBytes: 64 * 1024,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	r.socket = socket
	r.file = file
	return r.client, nil
}

func readDocker(ctx context.Context, client *http.Client, path string) ([]byte, error) {
	response, err := getDocker(ctx, client, path)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxJSON+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxJSON {
		return nil, errors.New("Docker Engine response exceeds worker limit")
	}
	return body, nil
}

func getDocker(ctx context.Context, client *http.Client, path string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("X-Otto-Background", "1")
	request.Header.Set("X-Kiri-Background", "1")
	request.Header.Set("User-Agent", "")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		_ = response.Body.Close()
		return nil, fmt.Errorf("Docker Engine returned HTTP %d", response.StatusCode)
	}
	return response, nil
}

func validID(id string) bool {
	// The Rust route handles spaced identifiers with native URL encoding.
	if len(id) == 0 || len(id) > 256 || strings.HasPrefix(id, "-") || strings.Contains(id, "..") {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_-.:", c)) {
			return false
		}
	}
	return true
}
