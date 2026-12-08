package apiclienthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"otto/internal/apiclient"
)

const (
	curlImportWorkerOp              = "curl-import"
	curlImportWorkerProtocolVersion = 1
)

var errCurlImportWorkerDeclined = errors.New("api curl-import worker declined")

type curlImportWorkerRequest struct {
	Version int                   `json:"version"`
	Input   curlImportWorkerInput `json:"input"`
}

// Deliberately carries ONLY the stateless curl-import operation and raw
// non-credential command string — never workspace IDs, stored secrets,
// auth tokens, environment variables, or daemon env.
type curlImportWorkerInput struct {
	Op   string `json:"op"`
	Curl string `json:"curl"`
}

type curlImportWorkerResponse struct {
	Version int                     `json:"version"`
	Output  *curlImportWorkerOutput `json:"output"`
	Error   string                  `json:"error"`
}

type curlImportWorkerOutput struct {
	Parsed *apiclient.ParsedCurl `json:"parsed"`
}

var curlBoundaryShortValueFlags = map[string]bool{
	"-X": true, "-H": true, "-d": true, "-u": true, "-F": true, "-A": true,
	"-e": true, "-b": true, "-c": true, "-o": true, "-m": true, "-x": true,
	"-w": true, "-T": true, "-E": true, "-r": true, "-K": true, "-U": true,
	"-y": true, "-Y": true, "-D": true, "-Q": true, "-z": true, "-P": true,
}

var curlBoundaryCredentialFlags = map[string]bool{
	"-u":                  true,
	"--user":              true,
	"--oauth2-bearer":     true,
	"-b":                  true,
	"--cookie":            true,
	"-c":                  true,
	"--cookie-jar":        true,
	"-U":                  true,
	"--proxy-user":        true,
	"--pass":              true,
	"--proxy-pass":        true,
	"--proxy-header":      true,
	"--aws-sigv4":         true,
	"-K":                  true,
	"--config":            true,
	"-n":                  true,
	"--netrc":             true,
	"--netrc-optional":    true,
	"--netrc-file":        true,
	"--negotiate":         true,
	"--ntlm":              true,
	"--ntlm-wb":           true,
	"--digest":            true,
	"--anyauth":           true,
	"--basic":             true,
	"--proxy-anyauth":     true,
	"--proxy-basic":       true,
	"--proxy-digest":      true,
	"--proxy-negotiate":   true,
	"--proxy-ntlm":        true,
	"-E":                  true,
	"--cert":              true,
	"--key":               true,
	"--proxy-cert":        true,
	"--proxy-key":         true,
	"--tlsuser":           true,
	"--tlspassword":       true,
	"--proxy-tlsuser":     true,
	"--proxy-tlspassword": true,
	"--krb":               true,
	"--delegation":        true,
	"--login-options":     true,
	"--sasl-authzid":      true,
	"--variable":          true,
	"--expand-header":     true,
	"--expand-data":       true,
	"--expand-url":        true,
}

func tokenizeCurlBoundary(input string) []string {
	var tokens []string
	var cur strings.Builder
	has := false
	for i := 0; i < len(input); {
		c, w := utf8.DecodeRuneInString(input[i:])
		i += w
		switch {
		case unicode.IsSpace(c):
			if has {
				tokens = append(tokens, cur.String())
				cur.Reset()
				has = false
			}
		case c == '\\':
			has = true
			if i < len(input) {
				nc, nw := utf8.DecodeRuneInString(input[i:])
				i += nw
				switch nc {
				case '\r':
					if i < len(input) && input[i] == '\n' {
						i++
					}
				case '\n':
				default:
					cur.WriteRune(nc)
				}
			}
		case c == '\'':
			has = true
			rest, after, closed := strings.Cut(input[i:], "'")
			cur.WriteString(rest)
			if closed {
				i = len(input) - len(after)
			} else {
				i = len(input)
			}
		case c == '"' || (c == '$' && i < len(input) && input[i] == '\''):
			has = true
			ansi := c == '$'
			quote := byte(c)
			if ansi {
				quote = '\''
				i++
			}
			for i < len(input) {
				b := input[i]
				i++
				if b == quote {
					break
				}
				if b != '\\' {
					cur.WriteByte(b)
					continue
				}
				if i == len(input) {
					break
				}
				esc := input[i]
				i++
				if ansi {
					switch esc {
					case 'n':
						esc = '\n'
					case 't':
						esc = '\t'
					case 'r':
						esc = '\r'
					}
					cur.WriteByte(esc)
					continue
				}
				switch esc {
				case '"', '\\', '$', '`':
					cur.WriteByte(esc)
				case '\n':
				default:
					cur.WriteByte('\\')
					cur.WriteByte(esc)
				}
			}
		default:
			has = true
			cur.WriteRune(c)
		}
	}
	if has {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

func expandCurlBoundaryShortFlags(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for i := range tokens {
		tok := tokens[i]
		if len(tok) <= 2 || !strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "--") || curlBoundaryShortValueFlags[tok[:2]] {
			out = append(out, tok)
			continue
		}
		for idx, ch := range tok[1:] {
			short := "-" + string(ch)
			if curlBoundaryShortValueFlags[short] {
				out = append(out, "-"+tok[idx+1:])
				break
			}
			out = append(out, short)
		}
	}
	return out
}

func curlValueLooksLikeAuth(v string) bool {
	lower := strings.ToLower(strings.TrimSpace(v))
	return strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ")
}

func curlJSONHasSensitiveField(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if apiclient.IsSensitiveHeader(k) {
				return true
			}
			if curlJSONHasSensitiveField(val) {
				return true
			}
		}
	case []any:
		for i := range x {
			if curlJSONHasSensitiveField(x[i]) {
				return true
			}
		}
	case string:
		return curlValueLooksLikeAuth(x)
	}
	return false
}

func curlQueryHasSensitiveParam(qs string) bool {
	qs, _, _ = strings.Cut(qs, "#")
	for _, part := range strings.Split(qs, "&") {
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		if apiclient.IsSensitiveHeader(k) || apiclient.IsSensitiveHeader(apiclient.PercentDecode(k)) {
			return true
		}
		if hasEq && (curlValueLooksLikeAuth(v) || curlValueLooksLikeAuth(apiclient.PercentDecode(v))) {
			return true
		}
	}
	return false
}

func curlURLHasUserinfo(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(trimmed, "@") {
		return false
	}
	if _, rest, ok := strings.Cut(trimmed, "://"); ok {
		authority := rest
		if cut := strings.IndexAny(authority, "/?#"); cut >= 0 {
			authority = authority[:cut]
		}
		if strings.Contains(authority, "@") {
			return true
		}
		u, err := url.Parse(trimmed)
		return err == nil && u.User != nil
	}
	authority := trimmed
	if cut := strings.IndexAny(authority, "/?#"); cut >= 0 {
		authority = authority[:cut]
	}
	if userinfo, host, ok := strings.Cut(authority, "@"); ok && host != "" && strings.Contains(userinfo, ":") {
		return true
	}
	return false
}

func curlURLHasSensitiveData(raw string) bool {
	if curlURLHasUserinfo(raw) {
		return true
	}
	if _, qs, ok := strings.Cut(raw, "?"); ok && curlQueryHasSensitiveParam(qs) {
		return true
	}
	return false
}

func curlDataHasSensitiveContent(raw string, allowFileAt bool) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	if allowFileAt && strings.HasPrefix(trimmed, "@") {
		return true
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil {
			return curlJSONHasSensitiveField(parsed)
		}
	}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, v, hasEq := strings.Cut(part, "=")
		if hasEq {
			if allowFileAt && strings.Contains(k, "@") {
				return true
			}
			if apiclient.IsSensitiveHeader(k) || apiclient.IsSensitiveHeader(apiclient.PercentDecode(k)) {
				return true
			}
			if curlValueLooksLikeAuth(v) || curlValueLooksLikeAuth(apiclient.PercentDecode(v)) {
				return true
			}
			continue
		}
		if allowFileAt && strings.Contains(part, "@") && !strings.Contains(part, " ") {
			return true
		}
		if curlValueLooksLikeAuth(part) {
			return true
		}
	}
	return false
}

// curlInputRequiresHostFallback reports whether raw curl input is empty or
// carries credential-bearing flags, sensitive headers, or URL userinfo that
// must never cross the external worker stdin/stdout pipe. Returning true keeps
// parsing strictly inside native host apiclient.ParseCurl with zero worker exec.
func curlInputRequiresHostFallback(input string) bool {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return true
	}
	tokens := expandCurlBoundaryShortFlags(tokenizeCurlBoundary(trimmed))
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
		} else if len(tok) > 2 && curlBoundaryShortValueFlags[tok[:2]] {
			flag = tok[:2]
			inline = tok[2:]
			hasInline = true
		}
		if curlBoundaryCredentialFlags[flag] {
			return true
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
		case "-H", "--header":
			if v, ok := take(); ok {
				if strings.HasPrefix(strings.TrimSpace(v), "@") {
					return true
				}
				if k, hv, hasColon := strings.Cut(v, ":"); hasColon {
					k = strings.TrimSpace(k)
					hv = strings.TrimSpace(hv)
					if apiclient.IsSensitiveHeader(k) || curlValueLooksLikeAuth(hv) {
						return true
					}
				} else if k, _, hasSemi := strings.Cut(v, ";"); hasSemi {
					if apiclient.IsSensitiveHeader(k) {
						return true
					}
				}
			}
		case "--url", "-x", "--proxy", "--preproxy", "--socks4", "--socks4a", "--socks5", "--socks5-hostname", "-e", "--referer":
			if v, ok := take(); ok && curlURLHasSensitiveData(v) {
				return true
			}
		case "-d", "--data", "--data-raw", "--data-ascii", "--data-binary", "--data-urlencode", "--url-query":
			if v, ok := take(); ok && curlDataHasSensitiveContent(v, flag != "--data-raw") {
				return true
			}
		case "--json":
			if v, ok := take(); ok && curlDataHasSensitiveContent(v, true) {
				return true
			}
		case "-F", "--form", "--form-string":
			if v, ok := take(); ok {
				if k, fv, hasEq := strings.Cut(v, "="); hasEq {
					if apiclient.IsSensitiveHeader(k) || curlValueLooksLikeAuth(fv) {
						return true
					}
				}
			}
		default:
			if strings.HasPrefix(flag, "-") {
				if curlBoundaryShortValueFlags[flag] {
					_, _ = take()
				}
				continue
			}
			if curlURLHasSensitiveData(tok) {
				return true
			}
		}
	}
	return false
}

func validateCurlKeyValueRows(raw any) ([]any, bool) {
	if raw == nil {
		return []any{}, true
	}
	rows, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	for i := range rows {
		m, ok := rows[i].(map[string]any)
		if !ok {
			return nil, false
		}
		if _, ok := m["key"].(string); !ok {
			return nil, false
		}
		if _, ok := m["value"].(string); !ok {
			return nil, false
		}
	}
	return rows, true
}

func validateParsedCurlOutput(parsed *apiclient.ParsedCurl) (apiclient.ParsedCurl, bool) {
	if parsed == nil || strings.TrimSpace(parsed.Method) == "" || strings.TrimSpace(parsed.URL) == "" {
		return apiclient.ParsedCurl{}, false
	}
	switch parsed.BodyMode {
	case "none", "json", "form", "raw", "multipart":
	default:
		return apiclient.ParsedCurl{}, false
	}
	headers, ok := validateCurlKeyValueRows(parsed.Headers)
	if !ok {
		return apiclient.ParsedCurl{}, false
	}
	query, ok := validateCurlKeyValueRows(parsed.Query)
	if !ok {
		return apiclient.ParsedCurl{}, false
	}
	authVal := parsed.Auth
	if authVal == nil {
		authVal = map[string]any{"type": "none"}
	} else if _, ok := authVal.(map[string]any); !ok {
		return apiclient.ParsedCurl{}, false
	}
	body := parsed.Body
	if parsed.BodyMode == "multipart" {
		var fields []map[string]any
		if err := json.Unmarshal([]byte(body), &fields); err != nil {
			return apiclient.ParsedCurl{}, false
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(fields); err != nil {
			return apiclient.ParsedCurl{}, false
		}
		body = strings.TrimSuffix(buf.String(), "\n")
	}
	return apiclient.ParsedCurl{
		Method:   parsed.Method,
		URL:      parsed.URL,
		Headers:  headers,
		Query:    query,
		BodyMode: parsed.BodyMode,
		Body:     body,
		Auth:     authVal,
	}, true
}

// NewProtocolCurlImporter adapts the Otto API plugin protocolVersion=1
// op="curl-import" stdin/stdout JSON-line worker contract into the stateless
// HTTP CurlImporter seam. Any credential-bearing input, worker decline
// ({"parsed":null}), malformed response, or runtime error returns an error so
// http.go falls back transparently to native host apiclient.ParseCurl.
func NewProtocolCurlImporter(
	exchange func(ctx context.Context, frame []byte) ([]byte, error),
) func(context.Context, string) (apiclient.ParsedCurl, error) {
	return func(ctx context.Context, rawCurl string) (apiclient.ParsedCurl, error) {
		if exchange == nil || curlInputRequiresHostFallback(rawCurl) {
			return apiclient.ParsedCurl{}, errCurlImportWorkerDeclined
		}
		frame, err := json.Marshal(curlImportWorkerRequest{
			Version: curlImportWorkerProtocolVersion,
			Input: curlImportWorkerInput{
				Op:   curlImportWorkerOp,
				Curl: rawCurl,
			},
		})
		if err != nil {
			return apiclient.ParsedCurl{}, err
		}
		frame = append(frame, '\n')
		reply, err := exchange(ctx, frame)
		if err != nil {
			return apiclient.ParsedCurl{}, err
		}
		var resp curlImportWorkerResponse
		if err := json.Unmarshal(reply, &resp); err != nil {
			return apiclient.ParsedCurl{}, err
		}
		if resp.Version != curlImportWorkerProtocolVersion || resp.Error != "" || resp.Output == nil || resp.Output.Parsed == nil {
			return apiclient.ParsedCurl{}, errCurlImportWorkerDeclined
		}
		validated, ok := validateParsedCurlOutput(resp.Output.Parsed)
		if !ok {
			return apiclient.ParsedCurl{}, errCurlImportWorkerDeclined
		}
		return validated, nil
	}
}

// NewValidatedPackageCurlImporter validates the installed api plugin manifest
// (schema=1, plugin=api, worker_protocol=1), canonical non-symlink containment,
// and executable SHA-256 before running one bounded empty-Env protocolVersion=1
// op="curl-import" call.
func NewValidatedPackageCurlImporter(
	versionDir string,
	timeout time.Duration,
) func(context.Context, string) (apiclient.ParsedCurl, error) {
	return NewProtocolCurlImporter(func(ctx context.Context, frame []byte) ([]byte, error) {
		return executeValidatedPackageFrame(ctx, versionDir, timeout, frame)
	})
}

// NewToggledCurlImporter returns a validated installed package curl importer
// when enabled is true, or nil (native host apiclient.ParseCurl fallback) when
// enabled is false.
func NewToggledCurlImporter(
	enabled bool,
	versionDir string,
	timeout time.Duration,
) func(context.Context, string) (apiclient.ParsedCurl, error) {
	if !enabled {
		return nil
	}
	return NewValidatedPackageCurlImporter(versionDir, timeout)
}
