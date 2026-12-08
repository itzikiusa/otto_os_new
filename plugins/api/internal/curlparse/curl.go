package curlparse

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrNativeParser = errors.New("curl input requires the native parser")
	ErrMissingURL   = errors.New("no URL found in curl command")
)

type ParsedCurl struct {
	Method   string `json:"method"`
	URL      string `json:"url"`
	Headers  []any  `json:"headers"`
	Query    []any  `json:"query"`
	BodyMode string `json:"body_mode"`
	Body     string `json:"body"`
	Auth     any    `json:"auth"`
}

type multipartField struct {
	Key      string  `json:"key"`
	Type     string  `json:"type"`
	Value    string  `json:"value"`
	Filename *string `json:"filename,omitempty"`
}

func tokenize(input string) []string {
	var tokens []string
	var current strings.Builder
	hasToken := false
	for i := 0; i < len(input); {
		c, width := utf8.DecodeRuneInString(input[i:])
		i += width
		switch {
		case unicode.IsSpace(c):
			if hasToken {
				tokens = append(tokens, current.String())
				current.Reset()
				hasToken = false
			}
		case c == '\\':
			hasToken = true
			if i < len(input) {
				c, n := utf8.DecodeRuneInString(input[i:])
				i += n
				switch c {
				case '\r':
					if i < len(input) && input[i] == '\n' {
						i++
					}
				case '\n':
				default:
					current.WriteRune(c)
				}
			}
		case c == '\'':
			hasToken = true
			rest, after, closed := strings.Cut(input[i:], "'")
			current.WriteString(rest)
			if closed {
				i = len(input) - len(after)
			} else {
				i = len(input)
			}
		case c == '"' || c == '$' && i < len(input) && input[i] == '\'':
			hasToken = true
			ansi := c == '$'
			quote := byte(c)
			if ansi {
				quote = '\''
				i++
			}
			for i < len(input) {
				c := input[i]
				i++
				if c == quote {
					break
				}
				if c != '\\' {
					current.WriteByte(c)
					continue
				}
				if i == len(input) {
					break
				}
				escaped := input[i]
				i++
				if ansi {
					switch escaped {
					case 'n':
						escaped = '\n'
					case 't':
						escaped = '\t'
					case 'r':
						escaped = '\r'
					}
					current.WriteByte(escaped)
					continue
				}
				switch escaped {
				case '"', '\\', '$', '`':
					current.WriteByte(escaped)
				case '\n':
				default:
					current.WriteByte('\\')
					current.WriteByte(escaped)
				}
			}
		default:
			hasToken = true
			current.WriteRune(c)
		}
	}
	if hasToken {
		tokens = append(tokens, current.String())
	}
	return tokens
}
func entry(k, v string) any { return map[string]any{"key": k, "value": v, "enabled": true} }
func PercentDecode(s string) string {
	out := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			b, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err == nil {
				out = append(out, byte(b))
				i += 2
			} else {
				out = append(out, s[i])
			}
		} else {
			out = append(out, s[i])
		}
	}
	return decodeLossy(out)
}
func formPairs(s string) []any {
	out := []any{}
	for _, part := range strings.Split(s, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		out = append(out, entry(PercentDecode(k), PercentDecode(v)))
	}
	return out
}
func encodeComponent(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~", rune(b)) {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}
func encodeData(s string) string {
	if strings.HasPrefix(s, "=") {
		return encodeComponent(s[1:])
	}
	if k, v, ok := strings.Cut(s, "="); ok {
		if !strings.Contains(k, "@") {
			return k + "=" + encodeComponent(v)
		}
		return s
	}
	if strings.HasPrefix(s, "@") || strings.Contains(s, "@") && !strings.Contains(s, " ") {
		return s
	}
	return encodeComponent(s)
}
func authHeader(s string) any {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "Bearer ") || strings.HasPrefix(s, "bearer ") {
		return map[string]any{"type": "bearer", "token": strings.TrimSpace(s[7:])}
	}
	if strings.HasPrefix(s, "Basic ") || strings.HasPrefix(s, "basic ") {
		encoded := strings.TrimSpace(s[6:])
		if b, err := base64.StdEncoding.Strict().DecodeString(encoded); err == nil && !strings.ContainsAny(encoded, "\r\n") && utf8.Valid(b) {
			u, p, _ := strings.Cut(string(b), ":")
			return map[string]any{"type": "basic", "username": u, "password": p}
		}
	}
	return map[string]any{"type": "api_key", "in": "header", "key": "Authorization", "value": s}
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiEqualFold(a, b string) bool {
	// The known header names on the right are ASCII.
	return isASCII(a) && strings.EqualFold(a, b)
}

func expandShortFlags(tokens []string) []string {
	var expanded []string
	for _, token := range tokens {
		if len(token) <= 2 || !strings.HasPrefix(token, "-") || strings.HasPrefix(token, "--") || shortValueFlags[token[:2]] {
			expanded = append(expanded, token)
			continue
		}
		for index, flag := range token[1:] {
			short := "-" + string(flag)
			if shortValueFlags[short] {
				expanded = append(expanded, "-"+token[index+1:])
				break
			}
			expanded = append(expanded, short)
		}
	}
	return expanded
}

func classifyJSON(body string) (bool, error) {
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return false, nil
	}
	// Rust and Go differ on surrogate escapes and maximum nested JSON depth.
	// Keep the original classification for those uncommon inputs.
	var depth int
	inString := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if inString {
			if c == '\\' {
				if i+2 < len(trimmed) && trimmed[i+1] == 'u' && (trimmed[i+2] == 'D' || trimmed[i+2] == 'd') {
					return false, ErrNativeParser
				}
				i++
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '[', '{':
			depth++
			if depth >= 128 {
				return false, ErrNativeParser
			}
		case ']', '}':
			depth--
		}
	}
	var parsed any
	return json.Unmarshal([]byte(trimmed), &parsed) == nil, nil
}

func multipartJSON(fields []multipartField) string {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	// The field type has no unsupported values for JSON encoding.
	_ = encoder.Encode(fields)
	return strings.TrimSuffix(data.String(), "\n")
}

// ParseCurl parses only; it never executes shell expansion or reads @files.
func ParseCurl(input string) (ParsedCurl, error) {
	tokens := expandShortFlags(tokenize(strings.TrimSpace(input)))
	headers := []any{}
	query := []any{}
	data := []string{}
	var forms []multipartField
	auth := any(map[string]any{"type": "none"})
	method, url, contentType := "", "", ""
	methodSet, contentTypeSet := false, false
	urlSet := false
	basicUser := ""
	basicSet := false
	encoded, jsonFlag, get, head := false, false, false, false
	pushHeader := func(k, v string) {
		for _, h := range headers {
			if asciiEqualFold(h.(map[string]any)["key"].(string), k) {
				return
			}
		}
		headers = append(headers, entry(k, v))
	}
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if i == 0 && tok == "curl" {
			continue
		}
		flag := tok
		inline := ""
		hasInline := false
		if strings.HasPrefix(tok, "--") {
			flag, inline, hasInline = strings.Cut(tok, "=")
		} else if len(tok) > 2 && shortValueFlags[tok[:2]] {
			flag = tok[:2]
			inline = tok[2:]
			hasInline = true
		}
		take := func() (string, bool) {
			if hasInline {
				return inline, true
			}
			if i+1 < len(tokens) {
				i++
				return tokens[i], true
			}
			return "", false
		}
		switch flag {
		case "-X", "--request":
			if v, ok := take(); ok {
				if !isASCII(v) {
					return ParsedCurl{}, ErrNativeParser
				}
				method = strings.ToUpper(v)
				methodSet = true
			}
		case "-H", "--header":
			if v, ok := take(); ok {
				if k, v, ok := strings.Cut(v, ":"); ok {
					k = strings.TrimSpace(k)
					v = strings.TrimSpace(v)
					if asciiEqualFold(k, "Authorization") {
						auth = authHeader(v)
					} else {
						if asciiEqualFold(k, "Content-Type") {
							contentType = v
							contentTypeSet = true
						}
						headers = append(headers, entry(k, v))
					}
				}
			}
		case "-d", "--data", "--data-raw", "--data-ascii", "--data-binary":
			if v, ok := take(); ok {
				data = append(data, v)
			}
		case "--data-urlencode":
			if v, ok := take(); ok {
				encoded = true
				data = append(data, encodeData(v))
			}
		case "--json":
			if v, ok := take(); ok {
				jsonFlag = true
				data = append(data, v)
			}
		case "-F", "--form", "--form-string":
			if v, ok := take(); ok {
				if k, v, ok := strings.Cut(v, "="); ok && strings.TrimSpace(k) != "" {
					row := multipartField{Key: k, Type: "text", Value: v}
					if flag != "--form-string" && strings.HasPrefix(v, "@") {
						path, _, _ := strings.Cut(v[1:], ";")
						path = strings.Trim(path, "\"")
						path = strings.ReplaceAll(path, "\\", "/")
						parts := strings.Split(path, "/")
						row.Type = "file"
						row.Value = ""
						row.Filename = &parts[len(parts)-1]
					}
					forms = append(forms, row)
				}
			}
		case "-u", "--user":
			if v, ok := take(); ok {
				basicUser = v
				basicSet = true
			}
		case "--oauth2-bearer":
			if v, ok := take(); ok {
				auth = map[string]any{"type": "bearer", "token": v}
			}
		case "-A", "--user-agent":
			if v, ok := take(); ok {
				pushHeader("User-Agent", v)
			}
		case "-e", "--referer":
			if v, ok := take(); ok {
				for strings.HasSuffix(v, ";auto") {
					v = strings.TrimSuffix(v, ";auto")
				}
				if v != "" {
					pushHeader("Referer", v)
				}
			}
		case "-b", "--cookie":
			if v, ok := take(); ok && strings.Contains(v, "=") {
				pushHeader("Cookie", v)
			}
		case "-I", "--head":
			head = true
		case "-G", "--get":
			get = true
		case "--url":
			if v, ok := take(); ok {
				url = v
				urlSet = true
			}
		default:
			if shortValueFlags[flag] || ignoredValueFlags[flag] {
				_, _ = take()
			} else if !strings.HasPrefix(flag, "-") && !urlSet {
				url = tok
				urlSet = true
			}
		}
	}
	if !urlSet {
		return ParsedCurl{}, ErrMissingURL
	}
	if jsonFlag {
		if !contentTypeSet {
			headers = append(headers, entry("Content-Type", "application/json"))
			contentType = "application/json"
		}
		pushHeader("Accept", "application/json")
	}
	if basicSet {
		u, p, _ := strings.Cut(basicUser, ":")
		auth = map[string]any{"type": "basic", "username": u, "password": p}
	}
	if base, qs, ok := strings.Cut(url, "?"); ok {
		url = base
		query = formPairs(qs)
	}
	if !methodSet {
		switch {
		case head:
			method = "HEAD"
		case len(forms) > 0 || len(data) > 0 && !get:
			method = "POST"
		default:
			method = "GET"
		}
	}
	body, mode := "", "none"
	combined := strings.Join(data, "&")
	if len(forms) > 0 {
		if strings.ContainsAny(input, "\u2028\u2029") {
			return ParsedCurl{}, ErrNativeParser
		}
		filtered := []any{}
		for _, h := range headers {
			if !asciiEqualFold(h.(map[string]any)["key"].(string), "Content-Type") {
				filtered = append(filtered, h)
			}
		}
		headers = filtered
		mode = "multipart"
		body = multipartJSON(forms)
	} else if len(data) > 0 {
		if get {
			query = append(query, formPairs(combined)...)
		} else {
			ct := strings.ToLower(contentType)
			isJSON := strings.Contains(ct, "application/json")
			if !isJSON {
				var err error
				isJSON, err = classifyJSON(combined)
				if err != nil {
					return ParsedCurl{}, err
				}
			}
			switch {
			case (encoded || strings.Contains(ct, "application/x-www-form-urlencoded")) && !isJSON:
				mode = "form"
			case isJSON:
				mode = "json"
			default:
				mode = "raw"
			}
			body = combined
		}
	}
	return ParsedCurl{Method: method, URL: url, Headers: headers, Query: query, BodyMode: mode, Body: body, Auth: auth}, nil
}
