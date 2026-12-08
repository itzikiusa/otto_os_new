package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"otto/internal/dbdrivers/model"
)

// All transfer requests, including fixed metadata/profile probes, share the
// same endpoint-bound redirect policy. Raw formats do not need legacy grid map
// negotiation, which would otherwise issue a credential-bearing preflight first.
func (d *Driver) rawHTTPConnection(ctx context.Context, cfg model.Config) (*httpConnection, error) {
	cached, e := d.connections.http.GetOrTryInit(ctx, cfg.CacheKey(), cfg.Lifecycle, func(*http.Client) bool { return true }, func(context.Context) (*http.Client, error) { return buildHTTPClient(cfg) })
	if e != nil {
		return nil, e
	}
	client := *cached
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return newHTTPConnection(cfg, &client, d.connections.parser, httpOptions{ReadonlyRefused: d.connections.memo(cfg.CacheKey())})
}

const rawSettingsSQL = "SELECT name FROM system.settings WHERE name = 'framing_output_format' FORMAT JSONCompact"

type rawHTTPFeatures struct {
	conn            *httpConnection
	framing, tagged bool
}

func (d *Driver) rawHTTPFeatures(ctx context.Context, cfg model.Config) (rawHTTPFeatures, error) {
	c, e := d.rawHTTPConnection(ctx, cfg)
	if e != nil {
		return rawHTTPFeatures{}, e
	}
	response, e := c.sendChecked(ctx, rawSettingsSQL)
	if e != nil {
		return rawHTTPFeatures{}, e
	}
	defer response.Body.Close()
	body, e := c.readCapped(ctx, response)
	if e != nil {
		return rawHTTPFeatures{}, e
	}
	rows, e := decodeJSONReply(body)
	if e != nil {
		return rawHTTPFeatures{}, e
	}
	features := rawHTTPFeatures{conn: c, tagged: validRawTag(response.Header.Get("X-ClickHouse-Exception-Tag"))}
	for _, row := range rows.Data {
		if len(row) > 0 && row[0] == "framing_output_format" {
			features.framing = true
		}
	}
	return features, nil
}
func (d *Driver) RawCapabilities(ctx context.Context, cfg model.Config) (RawCapabilities, error) {
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e := cfg.Check(); e != nil {
		return RawCapabilities{}, e
	}
	formats, e := d.DiscoverFormats(run, cfg)
	if e != nil {
		return RawCapabilities{}, e
	}
	if transportFor(cfg) == transportNative {
		return d.nativeCLICapabilities(cfg, formats), nil
	}
	features, e := d.rawHTTPFeatures(run, cfg)
	if e != nil {
		return RawCapabilities{}, upstream(e)
	}
	caps := RawCapabilities{Transport: "http", Framing: features.framing, FileFormats: []FileFormatCapability{}}
	if !features.framing && !features.tagged {
		caps.Reasons = []string{"Server exposes neither framed completion nor verified tagged HTTP late-error detection."}
		return caps, nil
	}
	caps.FileFormats = httpFileFormats(formats)
	for _, format := range formats {
		caps.Import = caps.Import || format.Input
		caps.Export = caps.Export || format.Output
	}
	return caps, nil
}
func (d *Driver) rawFormat(ctx context.Context, cfg model.Config, name string, input bool) (string, error) {
	formats, e := d.DiscoverFormats(ctx, cfg)
	if e != nil {
		return "", e
	}
	for _, format := range formats {
		if !strings.EqualFold(format.Name, name) {
			continue
		}
		if input && !format.Input || !input && !format.Output {
			return "", fmt.Errorf("clickhouse: selected format does not support this direction")
		}
		if format.Name == "" {
			break
		}
		for _, c := range format.Name {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
				return "", fmt.Errorf("clickhouse: invalid server format identifier")
			}
		}
		return format.Name, nil
	}
	return "", fmt.Errorf("clickhouse: requested format is absent from the server catalog")
}
func rawScopedConfig(cfg model.Config, database string) model.Config {
	if database != "" {
		cfg.Database = &database
	}
	return cfg
}
func rawQueryID(id string) string {
	if id == "" {
		return uuid.NewString()
	}
	return id
}

// RawExport streams server-formatted bytes, independently of legacy grid/cell
// exporters. The caller owns the writer; a failure can leave a partial artifact.
func (d *Driver) RawExport(ctx context.Context, cfg model.Config, request RawExportRequest, dst io.Writer) (RawResult, error) {
	result := RawResult{QueryID: rawQueryID(request.Options.QueryID)}
	if dst == nil {
		return result, fmt.Errorf("clickhouse: raw export writer is required")
	}
	if transportFor(cfg) == transportNative && d.nativeCLIFileRoute(request.Options) {
		return d.nativeCLIExport(ctx, cfg, request, dst)
	}
	if transportFor(cfg) == transportNative && d.nativeFiles != nil {
		return d.nativeFileExport(ctx, cfg, request, dst)
	}
	if transportFor(cfg) != transportHTTP {
		return result, fmt.Errorf("clickhouse: raw FORMAT export requires an explicitly selected HTTP transport")
	}
	if e := validateHTTPNativeAssets(request.Options); e != nil {
		return result, e
	}
	if e := validateTransferSettings(request.Options.Settings); e != nil {
		return result, e
	}
	cfg = rawScopedConfig(cfg, request.Database)
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e := cfg.Check(); e != nil {
		return result, e
	}
	artifactBytes := uint64(0)
	target, finish, abort, e := rawArtifactOutput(run, dst, request.Options.OutputEncoding, &artifactBytes)
	if e != nil {
		return result, e
	}
	defer abort()
	format, e := d.rawFormat(run, cfg, request.Options.Format, false)
	if e != nil {
		return result, e
	}
	sql, e := outputFormatSQL(run, d.connections.parser, request.Statement, format)
	if e != nil {
		return result, e
	}
	features, e := d.rawHTTPFeatures(run, cfg)
	if e != nil {
		return result, upstream(e)
	}
	cleanup := false
	operationID := result.QueryID
	defer func() {
		if cleanup || run.Err() != nil {
			features.killQueryID(operationID)
		}
	}()
	response, e := features.request(run, sql, request.Options, result.QueryID, nil)
	if e != nil {
		var network *url.Error
		cleanup = errors.As(e, &network)
	} else {
		cleanup = true
	}
	if e != nil {
		return result, upstream(e)
	}
	defer response.Body.Close()
	result, e = consumeRawHTTP(run, response, target, format, result.QueryID)
	if e == nil {
		e = finish()
	}
	result.Bytes = &artifactBytes
	if e == nil {
		cleanup = false
	} else {
		result.Completion = ""
	}
	return result, upstream(e)
}

// RawImport owns and closes input on every path. Input is read with backpressure
// and appended after the fixed INSERT FORMAT header, never buffered as a file.
func (d *Driver) RawImport(ctx context.Context, cfg model.Config, request RawImportRequest, input io.ReadCloser) (RawResult, error) {
	result := RawResult{QueryID: rawQueryID(request.Options.QueryID)}
	if input == nil {
		return result, fmt.Errorf("clickhouse: raw import reader is required")
	}
	if transportFor(cfg) == transportNative && d.nativeCLIFileRoute(request.Options) {
		return d.nativeCLIImport(ctx, cfg, request, input)
	}
	if transportFor(cfg) == transportNative && d.nativeFiles != nil {
		return d.nativeFileImport(ctx, cfg, request, input)
	}
	owned := &rawUploadBody{source: input, writeDone: make(chan struct{})}
	defer func() { _ = owned.Close(); _ = owned.waitWritten() }()
	if transportFor(cfg) != transportHTTP {
		return result, fmt.Errorf("clickhouse: raw FORMAT import requires an explicitly selected HTTP transport")
	}
	if e := validateHTTPNativeAssets(request.Options); e != nil {
		return result, e
	}
	if e := validateTransferSettings(request.Options.Settings); e != nil {
		return result, e
	}
	if request.Table == "" {
		return result, fmt.Errorf("clickhouse: raw import table is required")
	}
	if boolParam(cfg, "__read_only_execution") {
		return result, fmt.Errorf("clickhouse: raw import is forbidden by read-only execution")
	}
	cfg = rawScopedConfig(cfg, request.Database)
	run, cancel := cfg.Context(ctx)
	defer cancel()
	if e := cfg.Check(); e != nil {
		return result, e
	}
	stop := context.AfterFunc(run, func() { _ = owned.Close() })
	defer stop()
	format, e := d.rawFormat(run, cfg, request.Options.Format, true)
	if e != nil {
		return result, e
	}
	table := "`" + escapeIdentifier(request.Table) + "`"
	if cfg.Database != nil && *cfg.Database != "" {
		table = "`" + escapeIdentifier(*cfg.Database) + "`." + table
	}
	columns := []string{}
	for _, column := range request.Columns {
		if column == "" {
			return result, fmt.Errorf("clickhouse: empty import column")
		}
		columns = append(columns, "`"+escapeIdentifier(column)+"`")
	}
	sql := "INSERT INTO " + table
	if len(columns) > 0 {
		sql += " (" + strings.Join(columns, ",") + ")"
	}
	sql += " FORMAT " + format + "\n"
	counted := &rawCountReader{ctx: run, src: input, owner: owned}
	owned.reader = io.MultiReader(strings.NewReader(sql), counted)
	if request.Options.InputEncoding != "" && request.Options.InputEncoding != "identity" {
		// HTTP content decoding covers the entire body. Keep an already encoded
		// artifact byte-exact; only the generated INSERT identifiers/FORMAT go in
		// the query parameter. No user SQL, credentials or presigned URI is added.
		owned.reader = counted
	}
	features, e := d.rawHTTPFeatures(run, cfg)
	if e != nil {
		return result, upstream(e)
	}
	cleanup := false
	operationID := result.QueryID
	defer func() {
		if cleanup || run.Err() != nil {
			features.killQueryID(operationID)
		}
	}()
	response, e := features.request(run, sql, request.Options, result.QueryID, owned)
	if e != nil {
		var network *url.Error
		cleanup = errors.As(e, &network)
	} else {
		cleanup = true
	}
	if e != nil {
		count := owned.count.Load()
		result.Bytes = &count
		return result, upstream(e)
	}
	defer response.Body.Close()
	result, e = consumeRawHTTP(run, response, io.Discard, format, result.QueryID)
	// A server can finish its response before consuming the request body. Close
	// the response/body and join the transport writer, then independently require
	// source EOF, no source error, and successful request-body transmission.
	responseCloseErr := response.Body.Close()
	inputCloseErr := owned.Close()
	writeErr := owned.waitWritten()
	if e == nil {
		e = owned.requireComplete()
	}
	if e == nil {
		e = writeErr
	}
	if e == nil {
		e = responseCloseErr
	}
	if e == nil {
		e = inputCloseErr
	}
	count := owned.count.Load()
	result.Bytes = &count
	if e == nil {
		cleanup = false
	} else {
		result.Completion = ""
	}
	return result, upstream(e)
}
func (f rawHTTPFeatures) request(ctx context.Context, sql string, options RawOptions, id string, input io.ReadCloser) (*http.Response, error) {
	if !f.framing && !f.tagged {
		return nil, fmt.Errorf("clickhouse: server cannot verify raw HTTP late errors")
	}
	endpoint, e := url.Parse(f.conn.base)
	if e != nil {
		return nil, e
	}
	params := endpoint.Query()
	for key, value := range options.Settings {
		params.Set(key, value)
	}
	params.Set("query_id", id)
	if input != nil && options.InputEncoding != "" && options.InputEncoding != "identity" {
		// ClickHouse appends its own single newline between query-parameter SQL
		// and the decoded body. Supplying another would become an artifact byte.
		params.Set("query", strings.TrimSuffix(sql, "\n"))
	}
	if f.conn.database != nil {
		params.Set("database", *f.conn.database)
	}
	if f.conn.timezone != nil {
		params.Set("session_timezone", *f.conn.timezone)
	}
	if f.conn.readonly && !f.conn.readonlyRefused.Load() {
		params.Set("readonly", "2")
	}
	if f.framing {
		params.Set("framing_output_format", "JSONEachPacketBase64")
	}
	endpoint.RawQuery = params.Encode()
	var body io.Reader = strings.NewReader(sql)
	if input != nil {
		body = input
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), body)
	if e != nil {
		return nil, e
	}
	req.Header = f.conn.headers.Clone()
	req.Header.Set("Accept-Encoding", "identity")
	if input != nil && options.InputEncoding != "" && options.InputEncoding != "identity" {
		if !validHeader(options.InputEncoding) {
			return nil, fmt.Errorf("clickhouse: invalid input encoding")
		}
		req.Header.Set("Content-Encoding", options.InputEncoding)
	}
	client := *f.conn.client
	// Configured ClickHouse credentials belong to this endpoint. A redirect must
	// neither change methods nor forward custom authentication headers elsewhere.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if upload, ok := input.(*rawUploadBody); ok {
		trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { upload.gotConn.Store(true) }, WroteRequest: func(info httptrace.WroteRequestInfo) {
			upload.writeOnce.Do(func() { upload.writeErr = info.Err; close(upload.writeDone) })
		}}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	}
	response, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 || response.Header.Get("X-ClickHouse-Exception-Code") != "" && response.Header.Get("X-ClickHouse-Exception-Code") != "0" {
		defer response.Body.Close()
		message, e := f.conn.readCapped(ctx, response)
		if e != nil {
			return nil, e
		}
		return nil, fmt.Errorf("clickhouse: %s", strings.TrimSpace(message))
	}
	return response, nil
}
func consumeRawHTTP(ctx context.Context, response *http.Response, dst io.Writer, format, id string) (RawResult, error) {
	result := RawResult{QueryID: id}
	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return result, fmt.Errorf("clickhouse: unexpected protocol content encoding")
	}
	media, params, e := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if e == nil && media == "application/x-ndjson" && params["payload"] == "base64" {
		result, e = copyFramedHTTP(ctx, response.Body, dst, format, response.Header.Get("X-ClickHouse-Exception-Tag"))
		result.QueryID = id
		return result, e
	}
	n, e := copyTaggedHTTP(ctx, response.Body, dst, response.Header.Get("X-ClickHouse-Exception-Tag"))
	result.Bytes = &n
	if e == nil {
		result.Completion = "tagged-http-eof"
	}
	// Summary rows are optional; newline counting would corrupt binary formats.
	return result, e
}

type rawCountReader struct {
	ctx   context.Context
	src   io.Reader
	owner *rawUploadBody
}

func (r *rawCountReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	n, e := r.src.Read(p)
	r.owner.count.Add(uint64(n))
	if e == io.EOF {
		r.owner.eof.Store(true)
	} else if e != nil {
		r.owner.inputMu.Lock()
		r.owner.inputErr = e
		r.owner.inputMu.Unlock()
	}
	return n, e
}

type rawUploadBody struct {
	reader    io.Reader
	source    io.ReadCloser
	once      sync.Once
	err       error
	count     atomic.Uint64
	eof       atomic.Bool
	inputMu   sync.Mutex
	inputErr  error
	gotConn   atomic.Bool
	writeDone chan struct{}
	writeOnce sync.Once
	writeErr  error
	waitOnce  sync.Once
	waitErr   error
}

func (r *rawUploadBody) Read(p []byte) (int, error) { return r.reader.Read(p) }
func (r *rawUploadBody) Close() error               { r.once.Do(func() { r.err = r.source.Close() }); return r.err }
func (r *rawUploadBody) waitWritten() error {
	if !r.gotConn.Load() {
		return nil
	}
	r.waitOnce.Do(func() {
		select {
		case <-r.writeDone:
			r.waitErr = r.writeErr
		case <-time.After(5 * time.Second):
			r.waitErr = fmt.Errorf("clickhouse: upload writer did not terminate after body closure")
		}
	})
	return r.waitErr
}
func (r *rawUploadBody) requireComplete() error {
	r.inputMu.Lock()
	defer r.inputMu.Unlock()
	if r.inputErr != nil {
		return r.inputErr
	}
	if !r.eof.Load() {
		return fmt.Errorf("clickhouse: server completed before the full import source reached EOF")
	}
	return nil
}

func (f rawHTTPFeatures) killQueryID(id string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sql := "KILL QUERY WHERE query_id = '" + escape(id) + "' AND user = currentUser() ASYNC"
	request, e := http.NewRequestWithContext(ctx, http.MethodPost, f.conn.base, strings.NewReader(sql))
	if e != nil {
		return
	}
	request.Header = f.conn.headers.Clone()
	request.Header.Set("Accept-Encoding", "identity")
	client := *f.conn.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, e := client.Do(request)
	if e == nil {
		defer response.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 16*1024))
	}
}
