package clickhouse

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	dbformat "otto/internal/dbdrivers/format"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/sqlutil"
	"otto/internal/sqlast"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const defaultMaxExecutionSecs uint64 = 55
const readonlyProbeSQL = "SELECT getSetting('readonly') FORMAT TSV"

func stringValue(v *string) string {
	if v != nil {
		return *v
	}
	return ""
}
func boolParam(cfg model.Config, key string) bool {
	var value bool
	return json.Unmarshal(cfg.Params[key], &value) == nil && value
}
func tlsConfigFor(cfg model.Config, native bool) (*tls.Config, error) {
	roots, e := x509.SystemCertPool()
	if e != nil {
		roots = x509.NewCertPool()
	}
	if ca := stringValue(cfg.TLS.CACert); ca != "" {
		if !roots.AppendCertsFromPEM([]byte(ca)) {
			return nil, fmt.Errorf("clickhouse: bad CA PEM")
		}
	}
	config := &tls.Config{RootCAs: roots, InsecureSkipVerify: !cfg.TLS.Verify}
	cert, key := stringValue(cfg.TLS.ClientCert), stringValue(cfg.TLS.ClientKey)
	if (cert == "") != (key == "") {
		return nil, fmt.Errorf("clickhouse: client TLS certificate and key must both be provided")
	}
	if cert != "" {
		pair, e := tls.X509KeyPair([]byte(cert), []byte(key))
		if e != nil {
			return nil, fmt.Errorf("clickhouse: invalid client TLS identity: %w", e)
		}
		config.Certificates = []tls.Certificate{pair}
	}
	if native {
		config.ServerName = cfg.Host
		if host := cfg.ParamString("__tunnel_host"); host != nil {
			config.ServerName = *host
		}
	}
	if name := cfg.TLS.ServerName; name != nil && *name != "" {
		config.ServerName = *name
	}
	return config, nil
}
func buildHTTPClient(cfg model.Config) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 0
	transport.TLSHandshakeTimeout = 10 * time.Second
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tunnelHost := cfg.ParamString("__tunnel_host")
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if tunnelHost != nil {
			host, _, e := net.SplitHostPort(address)
			if e == nil && strings.EqualFold(host, *tunnelHost) {
				address = hostPort("127.0.0.1", cfg.Port)
			}
		}
		return dialer.DialContext(ctx, network, address)
	}
	if cfg.TLS.Enabled() {
		config, e := tlsConfigFor(cfg, false)
		if e != nil {
			return nil, e
		}
		transport.TLSClientConfig = config
	}
	return &http.Client{Transport: transport}, nil
}

type httpOptions struct {
	Database        *string
	QueryID         string
	TimeoutSecs     *uint64
	MapArrays       bool
	ReadonlyRefused *atomic.Bool
	RowCap          *uint64
}
type httpConnection struct {
	client              *http.Client
	parser              sqlast.Parser
	base                string
	headers             http.Header
	timezone, database  *string
	queryID, sessionID  string
	timeoutSecs         *uint64
	mapArrays, readonly bool
	readonlyRefused     *atomic.Bool
	rowCap              *uint64
}

func validHeader(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 32 && value[i] != '\t' || value[i] == 127 {
			return false
		}
	}
	return true
}
func newHTTPConnection(cfg model.Config, client *http.Client, parser sqlast.Parser, options httpOptions) (*httpConnection, error) {
	scheme := "http"
	if cfg.TLS.Enabled() {
		scheme = "https"
	}
	host := cfg.Host
	if original := cfg.ParamString("__tunnel_host"); original != nil {
		host = *original
	}
	user := "default"
	if cfg.User != nil {
		user = *cfg.User
	}
	key := stringValue(cfg.Password)
	if !validHeader(user) || !validHeader(key) {
		return nil, fmt.Errorf("clickhouse: invalid authentication header value")
	}
	timezone := "UTC"
	if configured := cfg.ParamString("timezone"); configured != nil && *configured != "" {
		timezone = *configured
	}
	database := options.Database
	if database == nil {
		database = cfg.Database
	}
	tz := &timezone
	if boolParam(cfg, "__ch_session_continued") {
		database = nil
		tz = nil
	}
	memo := options.ReadonlyRefused
	if memo == nil {
		memo = &atomic.Bool{}
	}
	return &httpConnection{client: client, parser: parser, base: scheme + "://" + hostPort(host, cfg.Port) + "/", headers: http.Header{"X-Clickhouse-User": []string{user}, "X-Clickhouse-Key": []string{key}}, timezone: tz, database: database, queryID: options.QueryID, sessionID: stringValue(cfg.ParamString("__ch_session")), timeoutSecs: options.TimeoutSecs, mapArrays: options.MapArrays, readonly: boolParam(cfg, "__read_only_execution"), readonlyRefused: memo, rowCap: options.RowCap}, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error { e := b.ReadCloser.Close(); b.cancel(); return e }
func durationSeconds(seconds uint64) time.Duration {
	limit := uint64(math.MaxInt64 / int64(time.Second))
	return time.Duration(min(seconds, limit)) * time.Second
}
func (c *httpConnection) request(ctx context.Context, sql string, readonly, export, jsonArray bool) (*http.Response, error) {
	endpoint, e := url.Parse(c.base)
	if e != nil {
		return nil, e
	}
	params := endpoint.Query()
	params.Set("enable_http_compression", "1")
	params.Set("output_format_json_quote_64bit_integers", "1")
	params.Set("output_format_json_quote_decimals", "1")
	if c.mapArrays {
		params.Set("output_format_json_map_as_array_of_tuples", "1")
		params.Set("output_format_json_named_tuples_as_objects", "0")
	}
	if readonly {
		params.Set("readonly", "2")
	}
	if c.timezone != nil {
		params.Set("session_timezone", *c.timezone)
	}
	if c.database != nil {
		params.Set("database", *c.database)
	}
	if c.queryID != "" {
		params.Set("query_id", c.queryID)
	}
	timeout := 24 * time.Hour
	if export {
		params.Set("output_format_json_array_of_rows", strconv.FormatBool(jsonArray))
		if jsonArray {
			params.Set("output_format_json_array_of_rows", "1")
		} else {
			params.Set("output_format_json_array_of_rows", "0")
		}
	} else {
		if c.sessionID != "" {
			params.Set("session_id", c.sessionID)
			params.Set("session_timeout", "60")
		}
		if c.rowCap != nil {
			params.Set("max_result_rows", strconv.FormatUint(*c.rowCap, 10))
			params.Set("result_overflow_mode", "break")
		}
		seconds := defaultMaxExecutionSecs
		if c.timeoutSecs != nil {
			seconds = *c.timeoutSecs
		}
		params.Set("max_execution_time", strconv.FormatUint(seconds, 10))
		grace := seconds
		if grace <= math.MaxUint64-5 {
			grace += 5
		}
		timeout = durationSeconds(grace)
	}
	endpoint.RawQuery = params.Encode()
	run, cancel := context.WithTimeout(ctx, timeout)
	request, e := http.NewRequestWithContext(run, http.MethodPost, endpoint.String(), strings.NewReader(sql))
	if e != nil {
		cancel()
		return nil, e
	}
	request.Header = c.headers.Clone()
	request.Header.Set("Accept-Encoding", "zstd")
	response, e := c.client.Do(request)
	if e != nil {
		cancel()
		if !export {
			c.killAfterTimeout(e)
		}
		return nil, e
	}
	response.Body = &cancelBody{ReadCloser: response.Body, cancel: cancel}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, e := c.readCapped(ctx, response)
		response.Body.Close()
		if e != nil {
			return nil, e
		}
		return nil, fmt.Errorf("%s", dbformat.CleanCHMessage(strings.TrimSpace(body)))
	}
	return response, nil
}
func (c *httpConnection) sendChecked(ctx context.Context, sql string) (*http.Response, error) {
	if !c.readonly || c.readonlyRefused.Load() {
		return c.request(ctx, sql, false, false, false)
	}
	response, e := c.request(ctx, sql, true, false, false)
	if e == nil {
		return response, nil
	}
	if strings.Contains(e.Error(), "Code: 164.") && strings.Contains(e.Error(), "Cannot modify 'readonly' setting") && c.profileReadOnly(ctx) {
		c.readonlyRefused.Store(true)
		return c.request(ctx, sql, false, false, false)
	}
	return nil, e
}
func (c *httpConnection) profileReadOnly(ctx context.Context) bool {
	response, e := c.request(ctx, readonlyProbeSQL, false, false, false)
	if e != nil {
		return false
	}
	defer response.Body.Close()
	text, e := c.readCapped(ctx, response)
	if e != nil {
		return false
	}
	level, e := strconv.ParseUint(strings.TrimSpace(text), 10, 8)
	return e == nil && level >= 1
}
func (c *httpConnection) postStream(ctx context.Context, sql string, jsonArray bool) (*http.Response, error) {
	return c.request(ctx, sql, c.readonly, true, jsonArray)
}
func (c *httpConnection) readCapped(ctx context.Context, response *http.Response) (string, error) {
	var body bytes.Buffer
	e := decodeWindows(ctx, response.Body, response.Header.Get("Content-Encoding"), true, func(window []byte) (bool, error) {
		if body.Len()+len(window) > httpResponseByteCap {
			return false, responseCapError()
		}
		_, e := body.Write(window)
		return true, e
	})
	if e != nil {
		c.killAfterTimeout(e)
		return "", e
	}
	return sqlutil.LossyUTF8([]byte(body.String())), nil
}
func (c *httpConnection) queryJSON(ctx context.Context, sql string) (rawRows, error) {
	formatted, e := outputFormatSQL(ctx, c.parser, sql, "JSONCompact")
	if e != nil {
		return emptyRawRows(), e
	}
	response, e := c.sendChecked(ctx, formatted)
	if e != nil {
		return emptyRawRows(), e
	}
	defer response.Body.Close()
	body, e := c.readCapped(ctx, response)
	if e != nil {
		return emptyRawRows(), e
	}
	return decodeJSONReply(body)
}
func (c *httpConnection) queryRaw(ctx context.Context, sql string) (string, error) {
	response, e := c.sendChecked(ctx, sql)
	if e != nil {
		return "", e
	}
	defer response.Body.Close()
	return c.readCapped(ctx, response)
}
func (c *httpConnection) queryCapped(ctx context.Context, sql string, cap uint64) (rawRows, error) {
	formatted, e := outputFormatSQL(ctx, c.parser, sql, "JSONCompact")
	if e != nil {
		return emptyRawRows(), e
	}
	response, e := c.sendChecked(ctx, formatted)
	if e != nil {
		return emptyRawRows(), e
	}
	defer response.Body.Close()
	state := newCompactStream(&cap)
	carry, pending := []byte{}, []byte{}
	stopped := false
	e = decodeWindows(ctx, response.Body, response.Header.Get("Content-Encoding"), true, func(window []byte) (bool, error) {
		carry = append(carry, window...)
		if end := bytes.LastIndexByte(carry, '\n'); end >= 0 {
			pending = append(pending, carry[:end+1]...)
			carry = append(carry[:0], carry[end+1:]...)
		}
		if len(carry) > httpResponseByteCap || state.Buffered() > httpResponseByteCap {
			return false, responseCapError()
		}
		if len(pending) >= streamParseChunkBytes {
			if e := state.PushLines(pending); e != nil {
				return false, e
			}
			pending = pending[:0]
			if state.stopped {
				stopped = true
				return false, nil
			}
		}
		return true, nil
	})
	if e != nil {
		response.Body.Close()
		c.killAfterTimeout(e)
		c.spawnKill()
		return emptyRawRows(), e
	}
	if !stopped {
		if len(carry) > 0 {
			pending = append(pending, carry...)
			pending = append(pending, '\n')
		}
		if len(pending) > 0 {
			if e = state.PushLines(pending); e != nil {
				return emptyRawRows(), e
			}
		}
	} else {
		response.Body.Close()
		c.spawnKill()
	}
	return state.Finish()
}
func (c *httpConnection) kill() {
	if c.queryID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request, e := http.NewRequestWithContext(ctx, http.MethodPost, c.base, strings.NewReader("KILL QUERY WHERE query_id = '"+escape(c.queryID)+"'"))
	if e != nil {
		return
	}
	request.Header = c.headers.Clone()
	response, e := c.client.Do(request)
	if e == nil {
		response.Body.Close()
	}
}
func (c *httpConnection) spawnKill() {
	if c.queryID != "" {
		go c.kill()
	}
}
func (c *httpConnection) killAfterTimeout(e error) {
	var timeout net.Error
	if errors.Is(e, context.DeadlineExceeded) || errors.As(e, &timeout) && timeout.Timeout() {
		c.kill()
	}
}
