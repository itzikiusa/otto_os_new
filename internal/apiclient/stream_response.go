package apiclient

import (
	"bytes"
	"errors"
	"golang.org/x/net/http/httpguts"
	"net/http"
	"strings"
)

func sourceVisibleASCII(v string) bool {
	for i := range v {
		if v[i] != '\t' && (v[i] < 32 || v[i] >= 127) {
			return false
		}
	}
	return true
}

// parseSourceResponse handles the bounded tungstenite0.29/httparse1.10 HTTP
// header grammar only. CL/TE/Trailer are opaque fields, not HTTP body framing.
// net/http.ReadResponse has different version/folding/body rules and cannot
// validate source acceptance. It is used only by Gorilla after normalization.
func parseSourceResponse(raw []byte) (*http.Response, error) {
	lines := bytes.Split(raw, []byte{'\n'})
	at := 0
	for at < len(lines) && len(bytes.TrimSuffix(lines[at], []byte{'\r'})) == 0 {
		at++
	}
	if at >= len(lines) {
		return nil, errors.New("incomplete source WebSocket response")
	}
	status := bytes.TrimSuffix(lines[at], []byte{'\r'})
	at++
	if len(status) < 12 || !bytes.HasPrefix(status, []byte("HTTP/1.1 ")) {
		return nil, errors.New("invalid source WebSocket response HTTP version")
	}
	code := 0
	for _, b := range status[9:12] {
		if b < '0' || b > '9' {
			return nil, errors.New("invalid source WebSocket status")
		}
		code = code*10 + int(b-'0')
	}
	if code < 100 {
		return nil, errors.New("invalid source WebSocket status")
	}
	if len(status) > 12 {
		if status[12] != ' ' {
			return nil, errors.New("invalid source WebSocket reason")
		}
		for _, b := range status[13:] {
			if b != '\t' && (b < 32 || b == 127) {
				return nil, errors.New("invalid source WebSocket reason")
			}
		}
	}
	h := http.Header{}
	count := 0
	for ; at < len(lines); at++ {
		line := bytes.TrimSuffix(lines[at], []byte{'\r'})
		if len(line) == 0 {
			return &http.Response{StatusCode: code, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: h}, nil
		}
		count++
		if count > 124 {
			return nil, errors.New("source WebSocket response header count exceeded")
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			return nil, errors.New("invalid source WebSocket response header")
		}
		name := string(line[:colon])
		value := strings.Trim(string(line[colon+1:]), " \t")
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return nil, errors.New("invalid source WebSocket response header")
		}
		h.Add(name, value)
	}
	return nil, errors.New("incomplete source WebSocket response")
}
