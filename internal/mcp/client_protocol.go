//go:build !otto_mcp_provider_disabled

package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"otto/internal/mcp/valuejson"
	"strings"
)

const MaxBodyBytes = 1024 * 1024
const clientProtocolVersion = "2024-11-05"

var stdioBaseEnv = []string{"HOME", "LOGNAME", "PATH", "SHELL", "TERM", "USER", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy", "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "DOCKER_HOST", "DOCKER_CONTEXT"}

func IsStdioBaseEnv(key string) bool {
	for _, name := range stdioBaseEnv {
		if name == key {
			return true
		}
	}
	return strings.HasPrefix(key, "XDG_")
}
func decodeClientJSON(raw []byte) (any, error) { return valuejson.DecodeOrdered(raw) }
func numericID(value any) (int64, bool) {
	switch v := value.(type) {
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	case int64:
		return v, true
	case int:
		return int64(v), true
	}
	return 0, false
}
func isResponse(message any) bool {
	obj := clientObject(message)
	_, method := obj["method"]
	_, result := obj["result"]
	_, failure := obj["error"]
	return !method && (result || failure)
}
func pickResponse(messages []any, id int64) map[string]any {
	var fallback map[string]any
	for _, message := range messages {
		if !isResponse(message) {
			continue
		}
		obj := clientObject(message)
		if actual, ok := numericID(obj["id"]); ok && actual == id {
			return obj
		}
		if fallback == nil {
			fallback = obj
		}
	}
	return fallback
}
func serverRequestAnswer(message any) map[string]any {
	obj := clientObject(message)
	method, ok := obj["method"].(string)
	id, hasID := obj["id"]
	if !ok || !hasID {
		return nil
	}
	if method == "ping" {
		return map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}}
	}
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "method not found"}}
}
func writeLine(writer io.Writer, value any) error {
	raw, err := valuejson.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}
	raw = append(raw, '\n')
	for len(raw) > 0 {
		n, err := writer.Write(raw)
		if err != nil {
			return fmt.Errorf("write: %w", err)
		}
		if n <= 0 || n > len(raw) {
			return errors.New("write: short write")
		}
		raw = raw[n:]
	}
	if flush, ok := writer.(interface{ Flush() error }); ok {
		if err := flush.Flush(); err != nil {
			return fmt.Errorf("flush: %w", err)
		}
	}
	return nil
}
func readUntilID(reader *bufio.Reader, reply io.Writer, wantID int64) (any, error) {
	total := 0
	for {
		line := []byte{}
		for {
			available, err := reader.ReadSlice('\n')
			if len(available) > MaxBodyBytes-total {
				return nil, errors.New("response exceeded size cap")
			}
			total += len(available)
			line = append(line, available...)
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil && err != io.EOF {
				return nil, fmt.Errorf("read: %w", err)
			}
			if err == io.EOF && len(line) == 0 {
				return nil, errors.New("server closed before responding")
			}
			break
		}
		text := strings.TrimSpace(lossyClientUTF8(line))
		if text == "" {
			continue
		}
		message, err := decodeClientJSON([]byte(text))
		if err != nil {
			continue
		}
		obj := clientObject(message)
		if _, hasMethod := obj["method"]; hasMethod {
			if answer := serverRequestAnswer(message); answer != nil && reply != nil {
				_ = writeLine(reply, answer)
			}
			continue
		}
		id, ok := numericID(obj["id"])
		if !ok || id != wantID || !isResponse(message) {
			continue
		}
		if _, present := obj["error"]; present {
			return nil, errors.New("server returned a JSON-RPC error")
		}
		return obj["result"], nil
	}
}
func validateInitializeResult(result any) (string, error) {
	obj := clientObject(result)
	version, ok := obj["protocolVersion"].(string)
	if !ok {
		return "", errors.New("initialize: missing protocolVersion")
	}
	switch version {
	case "2024-11-05", "2025-03-26", "2025-06-18":
	default:
		return "", fmt.Errorf("initialize: server offered unsupported protocolVersion (Otto offered %s; supports 2024-11-05, 2025-03-26, 2025-06-18)", clientProtocolVersion)
	}
	capabilities := clientObject(obj["capabilities"]) != nil
	info := clientObject(obj["serverInfo"])
	_, name := info["name"].(string)
	_, v := info["version"].(string)
	if !capabilities || !name || !v {
		return "", errors.New("initialize: malformed capabilities or serverInfo")
	}
	return version, nil
}

type sseParser struct {
	pending []byte
	data    *string
	sawData bool
}

func (p *sseParser) feed(chunk []byte) []any {
	p.pending = append(p.pending, chunk...)
	out := []any{}
	for {
		i := bytes.IndexByte(p.pending, '\n')
		if i < 0 {
			break
		}
		line := lossyClientUTF8(p.pending[:i])
		p.pending = p.pending[i+1:]
		p.line(strings.TrimSuffix(line, "\r"), &out)
	}
	return out
}
func (p *sseParser) finish() []any {
	out := []any{}
	if len(p.pending) > 0 {
		p.line(strings.TrimSuffix(lossyClientUTF8(p.pending), "\r"), &out)
		p.pending = nil
	}
	p.flush(&out)
	return out
}
func (p *sseParser) line(line string, out *[]any) {
	if line == "" {
		p.flush(out)
		return
	}
	if rest, ok := strings.CutPrefix(line, "data:"); ok {
		p.sawData = true
		rest = strings.TrimPrefix(rest, " ")
		if p.data == nil {
			p.data = &rest
		} else {
			*p.data += "\n" + rest
		}
	}
}
func (p *sseParser) flush(out *[]any) {
	if p.data != nil {
		if value, err := decodeClientJSON([]byte(*p.data)); err == nil {
			*out = append(*out, value)
		}
		p.data = nil
	}
}
func pickSSEResponse(text string, id int64) (map[string]any, error) {
	p := sseParser{}
	messages := p.feed([]byte(text))
	messages = append(messages, p.finish()...)
	if !p.sawData {
		return nil, errors.New("empty SSE stream")
	}
	if response := pickResponse(messages, id); response != nil {
		return response, nil
	}
	return nil, errors.New("no response for this request in SSE stream")
}
