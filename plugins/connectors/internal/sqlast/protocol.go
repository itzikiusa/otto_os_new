// Package sqlast is the private syntax-only interface to the pinned SQL parser.
// It does not authorize, execute, or translate SQL.
package sqlast

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

const ProtocolVersion = 2
const ParserVersion = "0.63.0"
const MaxRequestFrameBytes = 16 * 1024 * 1024

var ErrProtocol = errors.New("sql AST protocol error")
var ErrFrameTooLarge = errors.New("sql AST frame exceeds configured limit")

type Dialect string

const (
	Mysql      Dialect = "mysql"
	Postgres   Dialect = "postgres"
	Generic    Dialect = "generic"
	Clickhouse Dialect = "clickhouse"
)

func (d Dialect) Valid() bool { return d == Mysql || d == Postgres || d == Generic || d == Clickhouse }

type TokenizeOptions struct {
	Unescape      bool `json:"unescape"`
	RetainPartial bool `json:"retain_partial"`
}
type Request struct {
	Pattern  *string          `json:"pattern,omitempty"`
	Category string           `json:"category,omitempty"`
	Style    string           `json:"style,omitempty"`
	Protocol uint32           `json:"protocol"`
	ID       uint64           `json:"id"`
	Op       string           `json:"op"`
	Dialect  Dialect          `json:"dialect,omitempty"`
	Options  *TokenizeOptions `json:"options,omitempty"`
}
type WorkerError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func (e *WorkerError) Error() string { return e.Message }

type Response struct {
	Protocol uint32          `json:"protocol"`
	ID       uint64          `json:"id"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *WorkerError    `json:"error,omitempty"`
}

func ReadFrame(reader io.Reader, limit uint32) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 {
		return nil, ErrProtocol
	}
	if length > limit {
		return nil, ErrFrameTooLarge
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return nil, err
	}
	return payload, nil
}
func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := writer.Write(data)
		if n < 0 || n > len(data) {
			return io.ErrShortWrite
		}
		data = data[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
func WriteFrame(writer io.Writer, payload []byte, limit uint32) error {
	if len(payload) == 0 {
		return ErrProtocol
	}
	if uint64(len(payload)) > uint64(limit) {
		return ErrFrameTooLarge
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if err := writeAll(writer, header[:]); err != nil {
		return err
	}
	return writeAll(writer, payload)
}

// object enforces the private wire contract, including duplicate fields and
// strict Unicode. The source-facing SQL AST itself remains losslessly retained.
func object(raw []byte, allowed ...string) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) {
		return nil, ErrProtocol
	}
	if !validWireJSON(raw) {
		return nil, fmt.Errorf("%w: invalid JSON", ErrProtocol)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, ErrProtocol
	}
	accepted := map[string]bool{}
	for _, key := range allowed {
		accepted[key] = true
	}
	result := map[string]json.RawMessage{}
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, ErrProtocol
		}
		key, ok := token.(string)
		if !ok || result[key] != nil || !accepted[key] {
			return nil, ErrProtocol
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, ErrProtocol
		}
		result[key] = value
	}
	if _, err = decoder.Token(); err != nil {
		return nil, ErrProtocol
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, ErrProtocol
	}
	return result, nil
}
func DecodeRequest(raw []byte) (Request, error) {
	fields, err := object(raw, "protocol", "id", "op", "dialect", "options", "category", "style", "pattern")
	if err != nil {
		return Request{}, err
	}
	var request Request
	if json.Unmarshal(raw, &request) != nil || request.Protocol != ProtocolVersion || request.ID == 0 {
		return request, ErrProtocol
	}
	switch request.Op {
	case "regex_is_match":
		if len(fields) != 4 || request.Pattern == nil {
			return request, ErrProtocol
		}
	case "hello", "close", "html_extract", "html_select", "html_check_selector", "html_markdown":
		if len(fields) != 3 {
			return request, ErrProtocol
		}
	case "parse", "tokenize":
		if !request.Dialect.Valid() {
			return request, ErrProtocol
		}
		if request.Op == "parse" {
			if len(fields) != 4 {
				return request, ErrProtocol
			}
		} else {
			if len(fields) != 5 || request.Options == nil {
				return request, ErrProtocol
			}
			options, err := object(fields["options"], "unescape", "retain_partial")
			if err != nil || len(options) != 2 {
				return request, ErrProtocol
			}
			for _, value := range options {
				if !bytes.Equal(value, []byte("true")) && !bytes.Equal(value, []byte("false")) {
					return request, ErrProtocol
				}
			}
		}
	case "format":
		if len(fields) != 5 {
			return request, ErrProtocol
		}
		switch request.Category {
		case "expr", "value", "binary_operator", "object_name", "data_type":
		default:
			return request, ErrProtocol
		}
		if request.Style != "debug" && request.Style != "display" {
			return request, ErrProtocol
		}
	default:
		return request, ErrProtocol
	}
	return request, nil
}
func DecodeResponse(raw []byte, id uint64) (Response, error) {
	fields, err := object(raw, "protocol", "id", "result", "error")
	if err != nil {
		return Response{}, err
	}
	var response Response
	if err = json.Unmarshal(raw, &response); err != nil || response.Protocol != ProtocolVersion || response.ID != id {
		return response, ErrProtocol
	}
	hasResult := fields["result"] != nil && !bytes.Equal(fields["result"], []byte("null"))
	hasError := fields["error"] != nil && !bytes.Equal(fields["error"], []byte("null"))
	if hasResult == hasError || (fields["result"] != nil && fields["error"] != nil) {
		return response, ErrProtocol
	}
	if hasError {
		failure, err := decodeWorkerError(fields["error"])
		if err != nil {
			return response, err
		}
		response.Error = failure
	}
	return response, nil
}

func decodeWorkerError(raw []byte) (*WorkerError, error) {
	fields, err := object(raw, "kind", "message")
	if err != nil || len(fields) != 2 {
		return nil, ErrProtocol
	}
	var failure WorkerError
	if json.Unmarshal(raw, &failure) != nil || bytes.Equal(bytes.TrimSpace(fields["kind"]), []byte("null")) || bytes.Equal(bytes.TrimSpace(fields["message"]), []byte("null")) {
		return nil, ErrProtocol
	}
	switch failure.Kind {
	case "syntax", "tokenize", "protocol", "panic", "resource":
	default:
		return nil, ErrProtocol
	}
	return &failure, nil
}
