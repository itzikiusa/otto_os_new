package aws

import (
	"context"
	"encoding/hex"
	"fmt"
	"net/url"
	"otto/internal/chronotime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// This additive signer supports the explicitly requested ClickHouse S3 flow.
// The source console's CLI-based GET PresignS3 remains separate and unchanged.
type S3PresignOptions struct {
	Method      string
	Bucket, Key string
	Region      *string
	ExpiresIn   uint64
	Headers     map[string]string
	PathStyle   bool
}
type S3SignedURL struct {
	Method              string            `json:"method"`
	URL                 string            `json:"url"`
	Headers             map[string]string `json:"headers"`
	ExpiresAt           chronotime.Time   `json:"expires_at"`
	CredentialExpiresAt *chronotime.Time  `json:"credential_expires_at,omitempty"`
	Warning             *string           `json:"warning,omitempty"`
}

func (s S3SignedURL) String() string {
	return fmt.Sprintf("S3SignedURL{Method:%q ExpiresAt:%s}", s.Method, s.ExpiresAt)
}
func canonicalQuery(values url.Values) string {
	pairs := [][2]string{}
	for key, values := range values {
		for _, value := range values {
			pairs = append(pairs, [2]string{FormEncode(key), FormEncode(value)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i][0] == pairs[j][0] {
			return pairs[i][1] < pairs[j][1]
		}
		return pairs[i][0] < pairs[j][0]
	})
	parts := make([]string, len(pairs))
	for i, pair := range pairs {
		parts[i] = pair[0] + "=" + pair[1]
	}
	return strings.Join(parts, "&")
}
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

// SignS3URL signs an already formed escaped URI. Callers must retain URL and
// required Headers exactly and use req.Host for Headers["host"]. No path clean,
// redirect, method change or URL mutation is safe after signing. ExpiresAt is
// nominal; temporary credentials can expire sooner (or be revoked at any time).
func SignS3URL(t NativeTarget, method, rawObjectURL string, headers map[string]string, expires uint64, now time.Time) (S3SignedURL, error) {
	if method != "GET" && method != "PUT" {
		return S3SignedURL{}, invalid("presigning supports GET or PUT only")
	}
	return signS3URL(t, method, rawObjectURL, headers, expires, now)
}

// Multipart requests use the same canonical signer, with an internal method
// extension. Public presigning deliberately remains GET/PUT only.
func signS3URL(t NativeTarget, method, rawObjectURL string, headers map[string]string, expires uint64, now time.Time) (S3SignedURL, error) {
	if method != "GET" && method != "PUT" && method != "POST" && method != "DELETE" {
		return S3SignedURL{}, invalid("unsupported S3 request method")
	}
	if expires < 1 || expires > 604800 {
		return S3SignedURL{}, invalid("presigned lifetime must be 1..604800 seconds")
	}
	if t.AccessKeyID == "" || t.SecretAccessKey == "" || t.Region == "" || strings.ContainsAny(t.Region, "/\r\n") {
		return S3SignedURL{}, invalid("static credentials and region are required for presigning")
	}
	u, e := url.Parse(rawObjectURL)
	if e != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" {
		return S3SignedURL{}, invalid("invalid S3 object URL")
	}
	query, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return S3SignedURL{}, invalid("invalid S3 endpoint query")
	}
	for key := range query {
		if strings.HasPrefix(strings.ToLower(key), "x-amz-") {
			return S3SignedURL{}, invalid("S3 endpoint already contains signing parameters")
		}
	}
	signedHeaders := map[string]string{"host": u.Host}
	seen := map[string]bool{}
	for name, value := range headers {
		name = strings.ToLower(name)
		if !validHeaderName(name) || name == "authorization" || strings.ContainsFunc(value, func(c rune) bool { return unicode.IsControl(c) && c != '\t' }) {
			return S3SignedURL{}, invalid("invalid signed S3 header")
		}
		if seen[name] {
			return S3SignedURL{}, invalid("duplicate signed S3 header")
		}
		seen[name] = true
		value = strings.Join(strings.Fields(value), " ")
		if name == "host" && value != u.Host {
			return S3SignedURL{}, invalid("signed Host must match S3 URL")
		}
		signedHeaders[name] = value
	}
	names := make([]string, 0, len(signedHeaders))
	for name := range signedHeaders {
		names = append(names, name)
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, name := range names {
		canonicalHeaders.WriteString(name + ":" + signedHeaders[name] + "\n")
	}
	signed := strings.Join(names, ";")
	amzDate := now.UTC().Format("20060102T150405Z")
	date := amzDate[:8]
	scope := date + "/" + t.Region + "/s3/aws4_request"
	query.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	query.Set("X-Amz-Credential", t.AccessKeyID+"/"+scope)
	query.Set("X-Amz-Date", amzDate)
	query.Set("X-Amz-Expires", strconv.FormatUint(expires, 10))
	query.Set("X-Amz-SignedHeaders", signed)
	if t.SessionToken != nil {
		query.Set("X-Amz-Security-Token", *t.SessionToken)
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonical := method + "\n" + path + "\n" + canonicalQuery(query) + "\n" + canonicalHeaders.String() + "\n" + signed + "\nUNSIGNED-PAYLOAD"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + shaHex([]byte(canonical))
	key := signHMAC([]byte("AWS4"+t.SecretAccessKey), date)
	key = signHMAC(key, t.Region)
	key = signHMAC(key, "s3")
	key = signHMAC(key, "aws4_request")
	signature := hex.EncodeToString(signHMAC(key, toSign))
	u.RawQuery = canonicalQuery(query) + "&X-Amz-Signature=" + signature
	expiry, e := chronotime.FromTime(now.UTC().Add(time.Duration(expires) * time.Second))
	if e != nil {
		return S3SignedURL{}, internal(e)
	}
	return S3SignedURL{Method: method, URL: u.String(), Headers: signedHeaders, ExpiresAt: expiry}, nil
}
func encodeS3Key(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = FormEncode(p)
	}
	return strings.Join(parts, "/")
}
func (s *Service) PresignURL(ctx context.Context, a AccountRow, o S3PresignOptions) (S3SignedURL, error) {
	if o.Method != "GET" && o.Method != "PUT" {
		return S3SignedURL{}, invalid("presigning supports GET or PUT only")
	}
	return s.presignS3Request(ctx, a, o, nil)
}
func (s *Service) presignS3Request(ctx context.Context, a AccountRow, o S3PresignOptions, objectQuery url.Values) (S3SignedURL, error) {
	if e := ValidateS3Bucket(o.Bucket); e != nil {
		return S3SignedURL{}, e
	}
	if e := ValidateS3Key(o.Key); e != nil {
		return S3SignedURL{}, e
	}
	region, e := ResolveRegion(a, o.Region)
	if e != nil {
		return S3SignedURL{}, e
	}
	env, e := s.EnvFor(ctx, a, &region)
	if e != nil {
		return S3SignedURL{}, e
	}
	get := func(key string) string {
		for i := len(env) - 1; i >= 0; i-- {
			if env[i][0] == key {
				return env[i][1]
			}
		}
		return ""
	}
	ak, sk := get("AWS_ACCESS_KEY_ID"), get("AWS_SECRET_ACCESS_KEY")
	if ak == "" || sk == "" {
		return S3SignedURL{}, invalid("account did not resolve static AWS credentials for presigning")
	}
	target := NativeTarget{AccessKeyID: ak, SecretAccessKey: sk, Region: region}
	if token := get("AWS_SESSION_TOKEN"); token != "" {
		target.SessionToken = &token
	}
	rawEndpoint := "https://" + HostFor("s3", region)
	if endpoint := endpointOf(a); endpoint != nil {
		rawEndpoint = *endpoint
	}
	u, e := url.Parse(rawEndpoint)
	if e != nil || u.Host == "" {
		return S3SignedURL{}, invalid("invalid S3 endpoint URL")
	}
	prefix := strings.TrimRight(u.EscapedPath(), "/")
	var escaped string
	if o.PathStyle {
		escaped = prefix + "/" + FormEncode(o.Bucket) + "/" + encodeS3Key(o.Key)
	} else {
		u.Host = o.Bucket + "." + u.Host
		escaped = prefix + "/" + encodeS3Key(o.Key)
	}
	path, e := url.PathUnescape(escaped)
	if e != nil {
		return S3SignedURL{}, invalid("invalid S3 endpoint path")
	}
	u.Path = path
	u.RawPath = escaped
	query, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return S3SignedURL{}, invalid("invalid S3 endpoint query")
	}
	for key, values := range objectQuery {
		if query.Has(key) {
			return S3SignedURL{}, invalid("S3 endpoint query conflicts with upload request")
		}
		query[key] = append([]string(nil), values...)
	}
	u.RawQuery = query.Encode()
	expires := o.ExpiresIn
	if expires == 0 {
		expires = 3600
	}
	now := s.native.now()
	signed, e := signS3URL(target, o.Method, u.String(), o.Headers, expires, now)
	if e != nil {
		return S3SignedURL{}, e
	}
	role, _ := text(paramsOf(a), "role_arn")
	if role != "" {
		s.mu.Lock()
		if assumed, ok := s.assumed[a.ID]; ok && assumed.expires != nil {
			at := *assumed.expires
			signed.CredentialExpiresAt = &at
		}
		s.mu.Unlock()
	} else {
		signed.CredentialExpiresAt = s.credentials.ExpiresAt(a.ID)
	}
	if at := signed.CredentialExpiresAt; at != nil && at.Before(signed.ExpiresAt) {
		warning := "Signed with temporary credentials: the URL can stop working at " + at.RFC3339() + ", before its nominal expiry"
		signed.Warning = &warning
	}
	return signed, nil
}
