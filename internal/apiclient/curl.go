package apiclient

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func tokenize(input string) []string {
	r := []rune(input)
	out := []string{}
	cur := []rune{}
	has := false
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case unicode.IsSpace(c):
			if has {
				out = append(out, string(cur))
				cur = nil
				has = false
			}
		case c == '\\':
			has = true
			i++
			if i < len(r) {
				if r[i] == '\r' {
					if i+1 < len(r) && r[i+1] == '\n' {
						i++
					}
				} else if r[i] != '\n' {
					cur = append(cur, r[i])
				}
			}
		case c == '\'' || c == '"' || c == '$' && i+1 < len(r) && r[i+1] == '\'':
			has = true
			quote := c
			ansi := c == '$'
			if ansi {
				quote = '\''
				i++
			}
			for i++; i < len(r); i++ {
				c = r[i]
				if c == quote {
					break
				}
				if c == '\\' && (quote == '"' || ansi) {
					i++
					if i >= len(r) {
						break
					}
					e := r[i]
					if ansi {
						switch e {
						case 'n':
							e = '\n'
						case 't':
							e = '\t'
						case 'r':
							e = '\r'
						}
						cur = append(cur, e)
					} else {
						switch e {
						case '"', '\\', '$', '`':
							cur = append(cur, e)
						case '\n':
						default:
							cur = append(cur, '\\', e)
						}
					}
				} else {
					cur = append(cur, c)
				}
			}
		default:
			has = true
			cur = append(cur, c)
		}
	}
	if has {
		out = append(out, string(cur))
	}
	return out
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
	if strings.Contains(s, "@") && !strings.Contains(s, " ") {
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
		if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s[6:])); err == nil && utf8.Valid(b) {
			u, p, _ := strings.Cut(string(b), ":")
			return map[string]any{"type": "basic", "username": u, "password": p}
		}
	}
	return map[string]any{"type": "api_key", "in": "header", "key": "Authorization", "value": s}
}

// ParseCurl parses only; it never executes shell expansion or reads @files.
func ParseCurl(input string) (ParsedCurl, error) {
	tokens := tokenize(strings.TrimSpace(input))
	headers := []any{}
	query := []any{}
	data := []string{}
	forms := []any{}
	auth := any(map[string]any{"type": "none"})
	method, url, contentType := "", "", ""
	urlSet := false
	basicUser := ""
	basicSet := false
	encoded, jsonFlag, get, head := false, false, false, false
	pushHeader := func(k, v string) {
		for _, h := range headers {
			if strings.EqualFold(h.(map[string]any)["key"].(string), k) {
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
				method = strings.ToUpper(v)
			}
		case "-H", "--header":
			if v, ok := take(); ok {
				if k, v, ok := strings.Cut(v, ":"); ok {
					k = strings.TrimSpace(k)
					v = strings.TrimSpace(v)
					if strings.EqualFold(k, "Authorization") {
						auth = authHeader(v)
					} else {
						if strings.EqualFold(k, "Content-Type") {
							contentType = v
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
					row := map[string]any{"key": k, "type": "text", "value": v}
					if flag != "--form-string" && strings.HasPrefix(v, "@") {
						path, _, _ := strings.Cut(v[1:], ";")
						path = strings.Trim(path, "\"")
						path = strings.ReplaceAll(path, "\\", "/")
						parts := strings.Split(path, "/")
						row["type"] = "file"
						row["value"] = ""
						row["filename"] = parts[len(parts)-1]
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
		return ParsedCurl{}, errors.New("no URL found in curl command")
	}
	if jsonFlag {
		if contentType == "" {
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
	if method == "" {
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
		filtered := []any{}
		for _, h := range headers {
			if !strings.EqualFold(h.(map[string]any)["key"].(string), "Content-Type") {
				filtered = append(filtered, h)
			}
		}
		headers = filtered
		mode = "multipart"
		body = jsonText(forms)
	} else if len(data) > 0 {
		if get {
			query = append(query, formPairs(combined)...)
		} else {
			var v any
			isJSON := json.Unmarshal([]byte(combined), &v) == nil
			switch v.(type) {
			case map[string]any, []any:
			default:
				isJSON = false
			}
			ct := strings.ToLower(contentType)
			switch {
			case (encoded || strings.Contains(ct, "application/x-www-form-urlencoded")) && !(strings.Contains(ct, "application/json") || isJSON):
				mode = "form"
			case strings.Contains(ct, "application/json") || isJSON:
				mode = "json"
			default:
				mode = "raw"
			}
			body = combined
		}
	}
	return ParsedCurl{Method: method, URL: url, Headers: headers, Query: query, BodyMode: mode, Body: body, Auth: auth}, nil
}
