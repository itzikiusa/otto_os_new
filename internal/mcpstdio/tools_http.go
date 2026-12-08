package mcpstdio

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"otto/internal/mcp/valuejson"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/rustutf8"
)

const (
	toolsCallTimeout      = 20 * time.Second
	toolsTextTimeout      = 65 * time.Second
	toolsMaxBodyBytes     = 1024 * 1024
	toolsMaxTextBodyBytes = 6 * 1024 * 1024
	toolsMaxTextChars     = 256 * 1024
)

type toolsHTTP struct {
	client *http.Client
	base   string
	creds  toolsCredentials
}

func (h *toolsHTTP) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var input io.Reader
	hasJSON := method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch
	if hasJSON {
		raw, err := valuejson.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("request failed: %w", err)
		}
		input = bytes.NewReader(raw)
	}
	target, err := netguard.ParseURL(strings.TrimRight(h.base, "/") + "/api/v1" + path)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), input)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.creds.token)
	session := ""
	if h.creds.sessionID != nil {
		session = *h.creds.sessionID
	}
	req.Header.Set("X-Otto-Session", session)
	if hasJSON {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := h.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	return response, nil
}
func toolsReadBody(response *http.Response, limit int) ([]byte, error) {
	// Source first checks the declared length, then buffers and checks actual
	// bytes. Do not add a different total-input policy to the helper's requests.
	if response.ContentLength > int64(limit) {
		return nil, fmt.Errorf("response too large (%d bytes > %d cap)", response.ContentLength, limit)
	}
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("response too large (%d bytes > %d cap)", len(raw), limit)
	}
	return raw, nil
}
func (h *toolsHTTP) json(ctx context.Context, method, path string, body any, budget time.Duration) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	response, err := h.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := toolsReadBody(response, toolsMaxBodyBytes)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("%s", toolsDaemonError(response.StatusCode, raw))
	}
	return toolsParseOKBody(raw)
}
func (h *toolsHTTP) delete(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, toolsCallTimeout)
	defer cancel()
	response, err := h.request(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	// The source DELETE success ignores its body and has no JSON/cap boundary.
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		raw = nil
	}
	return fmt.Errorf("%s", toolsDaemonError(response.StatusCode, raw))
}
func (h *toolsHTTP) text(ctx context.Context, path string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, toolsTextTimeout)
	defer cancel()
	response, err := h.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", false, err
	}
	defer response.Body.Close()
	raw, err := toolsReadBody(response, toolsMaxTextBodyBytes)
	if err != nil {
		return "", false, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", false, fmt.Errorf("%s", toolsDaemonError(response.StatusCode, raw))
	}
	text, truncated := toolsTailText(rustutf8.Lossy(raw), toolsMaxTextChars)
	return text, truncated, nil
}
func toolsDaemonError(status int, raw []byte) string {
	var message string
	structured := false
	if value, err := orderedjson.Decode(raw); err == nil {
		candidate, present := serverField(value, "message")
		if !present {
			candidate, _ = serverField(value, "error")
		}
		message, structured = candidate.(string)
	}
	limit := 4000
	if !structured {
		message = rustutf8.Lossy(raw)
		limit = 300
	}
	chars := []rune(message)
	if len(chars) > limit {
		message = string(chars[:limit])
	}
	reason := http.StatusText(status)
	if reason == "" {
		reason = "<unknown status code>"
	}
	return fmt.Sprintf("daemon returned %d %s: %s", status, reason, message)
}
func toolsParseOKBody(raw []byte) (any, error) {
	empty := true
	for _, c := range raw {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' && c != '\f' {
			empty = false
			break
		}
	}
	if empty {
		return serverObject(orderedjson.Entry{Key: "ok", Value: true}), nil
	}
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("parse json: %w", err)
	}
	return value, nil
}
func toolsTailText(text string, limit int) (string, bool) {
	chars := []rune(text)
	if len(chars) <= limit {
		return text, false
	}
	kept := string(chars[len(chars)-limit:])
	for offset, r := range kept {
		if offset >= 512 {
			break
		}
		if r == '\n' {
			kept = kept[offset+1:]
			break
		}
	}
	return kept, true
}
