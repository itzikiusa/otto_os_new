package websocket

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ClientFrame mirrors the source closed tagged enum; unknown frames are ignored
// by a terminal connection after ParseClientFrame rejects them.
type ClientFrame interface{ clientFrame() }
type InputFrame struct {
	Data string
	User bool
}
type ResizeFrame struct{ Cols, Rows uint16 }
type ScrollbackFrame struct {
	Lines      uint64
	Cols, Rows *uint16
}
type SearchFrame struct{ Query string }
type ClaimFrame struct{ Cols, Rows *uint16 }
type PauseFrame struct{}
type ResumeFrame struct{}
type ResyncFrame struct {
	Lines      uint64
	Cols, Rows *uint16
}
type CreditFrame struct {
	Window          uint64
	BinarySnapshots bool
}
type AckFrame struct{ Bytes uint64 }
type ProbeFrame struct{ ID uint64 }

func (InputFrame) clientFrame()      {}
func (ResizeFrame) clientFrame()     {}
func (ScrollbackFrame) clientFrame() {}
func (SearchFrame) clientFrame()     {}
func (ClaimFrame) clientFrame()      {}
func (PauseFrame) clientFrame()      {}
func (ResumeFrame) clientFrame()     {}
func (ResyncFrame) clientFrame()     {}
func (CreditFrame) clientFrame()     {}
func (AckFrame) clientFrame()        {}
func (ProbeFrame) clientFrame()      {}

type rawField struct {
	name string
	raw  json.RawMessage
}

func terminalFields(raw []byte) (string, []rawField, error) {
	// Internally tagged Serde enums buffer Content before dispatch. Consequently
	// even unknown-field values contain valid Strings and finite JSON numbers;
	// this differs from a plain struct's IgnoredAny path in parseSubscribe.
	if e := validateContent(raw); e != nil {
		return "", nil, e
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "", nil, fmt.Errorf("empty frame")
	}
	if raw[0] == '[' {
		var entries []json.RawMessage
		if e := json.Unmarshal(raw, &entries); e != nil {
			return "", nil, e
		}
		if len(entries) == 0 {
			return "", nil, fmt.Errorf("missing tag")
		}
		tag, e := sourceString(entries[0])
		if e != nil {
			return "", nil, e
		}
		names := frameFields(tag)
		if names == nil {
			return "", nil, fmt.Errorf("unknown frame")
		}
		if len(entries)-1 > len(names) {
			return "", nil, fmt.Errorf("extra sequence fields")
		}
		out := make([]rawField, len(entries)-1)
		for i, x := range entries[1:] {
			out[i] = rawField{names[i], x}
		}
		return tag, out, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return "", nil, fmt.Errorf("expected frame object")
	}
	tag := ""
	seenTag := false
	var fields []rawField
	for d.More() {
		key, e := d.Token()
		if e != nil {
			return "", nil, e
		}
		k, ok := key.(string)
		if !ok {
			return "", nil, fmt.Errorf("invalid key")
		}
		var value json.RawMessage
		if e = d.Decode(&value); e != nil {
			return "", nil, e
		}
		if k == "type" {
			if seenTag {
				return "", nil, fmt.Errorf("duplicate tag")
			}
			seenTag = true
			tag, e = sourceString(value)
			if e != nil {
				return "", nil, e
			}
		} else {
			fields = append(fields, rawField{k, value})
		}
	}
	if _, e = d.Token(); e != nil {
		return "", nil, e
	}
	if !seenTag || frameFields(tag) == nil {
		return "", nil, fmt.Errorf("unknown frame tag")
	}
	return tag, fields, nil
}
func frameFields(tag string) []string {
	switch tag {
	case "input":
		return []string{"data", "user"}
	case "resize":
		return []string{"cols", "rows"}
	case "scrollback":
		return []string{"lines", "cols", "rows"}
	case "search":
		return []string{"query"}
	case "claim":
		return []string{"cols", "rows"}
	case "pause", "resume":
		return []string{}
	case "resync":
		return []string{"lines", "cols", "rows"}
	case "credit":
		return []string{"window", "binary_snapshots"}
	case "ack":
		return []string{"bytes"}
	case "probe":
		return []string{"id"}
	default:
		return nil
	}
}
func ParseClientFrame(raw []byte) (ClientFrame, error) {
	tag, fields, e := terminalFields(raw)
	if e != nil {
		return nil, e
	}
	known := frameFields(tag)
	values := map[string]json.RawMessage{}
	for _, f := range fields {
		for _, name := range known {
			if f.name == name {
				if _, found := values[name]; found {
					return nil, fmt.Errorf("duplicate %s", name)
				}
				values[name] = f.raw
				break
			}
		}
	}
	str := func(name string) (string, error) {
		v, ok := values[name]
		if !ok {
			return "", fmt.Errorf("missing %s", name)
		}
		return sourceString(v)
	}
	number := func(name string, required bool, bits int) (uint64, error) {
		v, ok := values[name]
		if !ok {
			if required {
				return 0, fmt.Errorf("missing %s", name)
			}
			return 0, nil
		}
		return strconv.ParseUint(string(v), 10, bits)
	}
	boolean := func(name string, defaultValue bool) (bool, error) {
		v, ok := values[name]
		if !ok {
			return defaultValue, nil
		}
		if string(v) != "true" && string(v) != "false" {
			return false, fmt.Errorf("invalid bool %s", name)
		}
		return string(v) == "true", nil
	}
	grid := func() (*uint16, *uint16, error) {
		var cols, rows *uint16
		for i, name := range []string{"cols", "rows"} {
			raw, found := values[name]
			if !found || string(raw) == "null" {
				continue
			}
			n, e := strconv.ParseUint(string(raw), 10, 16)
			if e != nil {
				return nil, nil, e
			}
			v := uint16(n)
			if i == 0 {
				cols = &v
			} else {
				rows = &v
			}
		}
		return cols, rows, nil
	}
	switch tag {
	case "input":
		data, e := str("data")
		if e != nil {
			return nil, e
		}
		user, e := boolean("user", true)
		if e != nil {
			return nil, e
		}
		return InputFrame{data, user}, nil
	case "resize":
		cols, e := number("cols", true, 16)
		if e != nil {
			return nil, e
		}
		rows, e := number("rows", true, 16)
		if e != nil {
			return nil, e
		}
		return ResizeFrame{uint16(cols), uint16(rows)}, nil
	case "scrollback", "resync":
		lines, e := number("lines", tag == "scrollback", 64)
		if e != nil {
			return nil, e
		}
		cols, rows, e := grid()
		if e != nil {
			return nil, e
		}
		if tag == "scrollback" {
			return ScrollbackFrame{lines, cols, rows}, nil
		}
		return ResyncFrame{lines, cols, rows}, nil
	case "claim":
		cols, rows, e := grid()
		if e != nil {
			return nil, e
		}
		return ClaimFrame{cols, rows}, nil
	case "search":
		query, e := str("query")
		if e != nil {
			return nil, e
		}
		return SearchFrame{query}, nil
	case "pause":
		return PauseFrame{}, nil
	case "resume":
		return ResumeFrame{}, nil
	case "credit":
		window, e := number("window", false, 64)
		if e != nil {
			return nil, e
		}
		binary, e := boolean("binary_snapshots", false)
		if e != nil {
			return nil, e
		}
		return CreditFrame{window, binary}, nil
	case "ack":
		n, e := number("bytes", true, 64)
		if e != nil {
			return nil, e
		}
		return AckFrame{n}, nil
	case "probe":
		id, e := number("id", false, 64)
		if e != nil {
			return nil, e
		}
		return ProbeFrame{id}, nil
	}
	return nil, fmt.Errorf("unknown frame")
}

// validateContent preserves Serde Content buffering: String validation applies
// recursively, including unknown values. Root JSON recursion is bounded by the
// source serde_json default (128 remaining container levels, 127 usable).
func validateContent(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	depth := 0
	for {
		start := d.InputOffset()
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		switch v := tok.(type) {
		case json.Delim:
			if v == '{' || v == '[' {
				depth++
				if depth >= 128 {
					return fmt.Errorf("recursion limit exceeded")
				}
			} else {
				depth--
			}
		case string:
			part := bytes.TrimLeft(raw[start:d.InputOffset()], " ,:\r\n\t")
			if _, e := sourceString(part); e != nil {
				return e
			}
		case json.Number:
			if _, e := strconv.ParseFloat(string(v), 64); e != nil {
				return e
			}
		}
	}
	if !json.Valid(raw) {
		return fmt.Errorf("invalid JSON")
	}
	return nil
}
func decodeInput(data string) ([]byte, error) {
	if strings.ContainsAny(data, "\r\n") {
		return nil, fmt.Errorf("invalid base64 whitespace")
	}
	return base64.StdEncoding.Strict().DecodeString(data)
}
func viewOnly(view string) bool               { return view == "1" || view == "true" }
func resumeOnAttach(canInput, view bool) bool { return canInput && !view }
func wakesOnInput(view, user, live bool) bool { return view && user && !live }

const DefaultAttachHistoryLines = 4000

func requestedHistory(lines uint64) int {
	if lines == 0 || lines > DefaultAttachHistoryLines {
		return DefaultAttachHistoryLines
	}
	return int(lines)
}

type Snapshot struct {
	Data   []byte
	Epoch  uint64
	Binary bool
}

func buildSnapshot(data []byte, epoch uint64, binary bool) Snapshot {
	return Snapshot{Data: append([]byte(nil), data...), Epoch: epoch, Binary: binary && len(data) > 0}
}
func (s Snapshot) Header() string {
	if s.Binary {
		return fmt.Sprintf(`{"type":"scrollback","epoch":%d,"binary":true,"len":%d}`, s.Epoch, len(s.Data))
	}
	return fmt.Sprintf(`{"type":"scrollback","data":"%s","epoch":%d}`, base64.StdEncoding.EncodeToString(s.Data), s.Epoch)
}

type SearchMatch struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

func searchResultFrame(query string, matches []SearchMatch) string {
	if matches == nil {
		matches = []SearchMatch{}
	}
	raw, _ := json.Marshal(struct {
		Type    string        `json:"type"`
		Query   string        `json:"query"`
		Matches []SearchMatch `json:"matches"`
	}{"search_result", query, matches})
	return string(raw)
}

// attachViewOnly implements the only observed AttachQuery field. Decoded bytes
// suffice: both the field name and its two meaningful values are ASCII; Rust's
// UTF-8 replacement can never change an invalid sequence into one of them.
func attachViewOnly(raw string) (bool, error) {
	decode := func(s string) string {
		b := make([]byte, 0, len(s))
		hex := func(c byte) (byte, bool) {
			switch {
			case c >= '0' && c <= '9':
				return c - '0', true
			case c >= 'a' && c <= 'f':
				return c - 'a' + 10, true
			case c >= 'A' && c <= 'F':
				return c - 'A' + 10, true
			}
			return 0, false
		}
		for i := 0; i < len(s); i++ {
			if s[i] == '+' {
				b = append(b, ' ')
				continue
			}
			if s[i] == '%' && i+2 < len(s) {
				a, ok := hex(s[i+1])
				c, ok2 := hex(s[i+2])
				if ok && ok2 {
					b = append(b, a*16+c)
					i += 2
					continue
				}
			}
			b = append(b, s[i])
		}
		return string(b)
	}
	seen, view := false, false
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		if decode(k) != "view" {
			continue
		}
		if seen {
			return false, fmt.Errorf("duplicate field `view`")
		}
		seen = true
		view = viewOnly(decode(v))
	}
	return view, nil
}
