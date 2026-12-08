package clickhouse

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
	"otto/internal/dbdrivers/model"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/sqlast"
)

// Immutable host composition. Explicit callers retain their restricted
// QualifiedFormats directions. The verified source-selected factory enables the
// artifact's observed format catalog instead; format availability is independent
// of the transport-security and owned-stream completion qualifications.
type NativeCLITransferOptions = rawtransfer.NativeCLITransferOptions
type nativeCLITransferSession struct {
	stdin          io.WriteCloser
	stdout, stderr io.ReadCloser
	wait           func(context.Context) error
	close          func(context.Context) error
	joined         func() bool
}
type nativeCLITransfers struct {
	options      NativeCLITransferOptions
	localFormats []FormatInfo
	open         func(context.Context, model.Config, string, string, map[string]string, NativeCLIAssets) (*nativeCLITransferSession, error)
	discover     func(context.Context, model.Config) ([]FormatInfo, error)
	kill         func(model.Config, string)
}

func NewWithTransfers(parser sqlast.Parser, files NativeFileTransferOptions, options NativeCLITransferOptions) (*Driver, error) {
	d, e := NewWithNativeFiles(parser, files)
	if e != nil {
		return nil, e
	}
	cli, e := newNativeCLITransfers(options)
	if e != nil {
		return nil, e
	}
	if e = verifyNativeCLIArtifact(context.Background(), options.Binary, options.SHA256); e != nil {
		return nil, e
	}
	d.nativeCLI = cli
	return d, nil
}
func newNativeCLITransfers(options NativeCLITransferOptions) (*nativeCLITransfers, error) {
	artifact, known := nativeCLIArtifactForSHA(options.SHA256)
	if !known || !filepath.IsAbs(options.Binary) || !filepath.IsAbs(options.SpoolDirectory) || options.MaxArtifactBytes <= 0 || options.MaxDecodedBytes <= 0 {
		return nil, errors.New("clickhouse: qualified native CLI artifact and positive transfer bounds required")
	}
	info, e := os.Lstat(options.SpoolDirectory)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("clickhouse: native CLI spool must be a private nonsymlink directory")
	}
	local := map[string]FormatInfo{}
	for _, f := range artifact.Formats {
		local[f.Name] = f
	}
	seen := map[string]bool{}
	for _, f := range options.QualifiedFormats {
		l, ok := local[f.Name]
		if !ok || seen[f.Name] || f.Input && !l.Input || f.Output && !l.Output || !f.Input && !f.Output {
			return nil, errors.New("clickhouse: invalid native CLI direction qualification")
		}
		seen[f.Name] = true
	}
	options.QualifiedFormats = append([]FormatInfo{}, options.QualifiedFormats...)
	adapter := &nativeCLITransfers{options: options, localFormats: artifact.Formats, kill: nativeTransferKillExact}
	adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
		plan, e := PrepareNativeCLIWithAssets(options.SpoolDirectory, options.Binary, options.SHA256, cfg, sql, id, settings, assets)
		if e != nil {
			return nil, e
		}
		session := &nativeCLITransferSession{close: plan.Close, joined: plan.Joined}
		stream, e := plan.Start(ctx)
		if e != nil {
			return session, e
		}
		session.stdin, session.stdout, session.stderr, session.wait = stream.Stdin, stream.Stdout, stream.Stderr, stream.Wait
		return session, nil
	}
	return adapter, nil
}
func (c *nativeCLITransfers) connectionEligible(cfg model.Config) bool {
	if nativeCLITransportCheck(cfg) != nil {
		return false
	}
	// TLS eligibility requires the host's positive artifact qualification.
	// Mode and secure-port selection share the same relay/config path.
	if (cfg.TLS.Enabled() || cfg.Port%10000 == 9440) && !c.options.TLSQualified {
		return false
	}
	if boolParam(cfg, "__read_only_execution") && !c.options.ManagedReadonlyQualified {
		return false
	}
	return true
}

// Native's optimized file codec retains its identity-only contract. Catalog
// admission must not authorize the different CLI Native settings/encoding path.
func (c *nativeCLITransfers) availableFormats() []FormatInfo {
	if !c.options.UsesSelectedCatalog() {
		return c.options.QualifiedFormats
	}
	formats := make([]FormatInfo, 0, len(c.localFormats))
	for _, f := range c.localFormats {
		if !strings.EqualFold(f.Name, "Native") {
			formats = append(formats, f)
		}
	}
	return formats
}

func nativeCLIRequestAssets(options RawOptions) NativeCLIAssets {
	if options.NativeAssets == nil {
		return NativeCLIAssets{}
	}
	return *options.NativeAssets
}
func (d *Driver) nativeCLICapabilities(cfg model.Config, remote []FormatInfo) RawCapabilities {
	caps := nativeFileCapabilities(remote, d.nativeFiles != nil)
	if d.nativeCLI == nil || !d.nativeCLI.connectionEligible(cfg) {
		return caps
	}
	local, qualified := map[string]FormatInfo{}, map[string]FormatInfo{}
	for _, f := range d.nativeCLI.localFormats {
		local[f.Name] = f
	}
	for _, f := range d.nativeCLI.availableFormats() {
		qualified[f.Name] = f
	}
	existing := map[string]int{}
	for i, f := range caps.FileFormats {
		existing[f.Name] = i
	}
	for _, f := range remote {
		l, ok := local[f.Name]
		if !ok {
			continue
		}
		q := qualified[f.Name]
		input, output := f.Input && l.Input && q.Input, f.Output && l.Output && q.Output
		if !input && !output {
			continue
		}
		c := FileFormatCapability{Name: f.Name, Input: input, Output: output, InputEncodings: fileDirectionEncodings(input, "identity", "gzip", "zstd"), OutputEncodings: fileDirectionEncodings(output, "identity", "gzip", "zstd"), Settings: true}
		if i, ok := existing[f.Name]; ok {
			caps.FileFormats[i] = c
		} else {
			caps.FileFormats = append(caps.FileFormats, c)
		}
		caps.Import = caps.Import || input
		caps.Export = caps.Export || output
	}
	caps.Reasons = []string{"Native client formats are the direction intersection of this server and the verified selected client artifact (or an explicit host restriction). TLS, managed readonly and trusted local assets retain their qualified support."}
	return caps
}
func (d *Driver) nativeCLISelectedFormat(ctx context.Context, cfg model.Config, name string, input bool) (string, error) {
	if !d.nativeCLI.connectionEligible(cfg) {
		return "", errors.New("clickhouse: native client connection security equivalence is not qualified")
	}
	discover := d.nativeCLI.discover
	if discover == nil {
		discover = d.DiscoverFormats
	}
	remote, e := discover(ctx, cfg)
	if e != nil {
		return "", e
	}
	// The optimized Native codec has its own identity-only qualification. It
	// cannot authorize CLI Native settings/compression or any other CLI path.
	cliOnly := &Driver{nativeCLI: d.nativeCLI}
	for _, f := range cliOnly.nativeCLICapabilities(cfg, remote).FileFormats {
		if !strings.EqualFold(f.Name, name) {
			continue
		}
		if input && !f.Input || !input && !f.Output {
			break
		}
		for _, c := range f.Name {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
				return "", errors.New("clickhouse: invalid native format identifier")
			}
		}
		return f.Name, nil
	}
	return "", errors.New("clickhouse: native format direction is not available in the qualified local/remote catalog intersection")
}
func (d *Driver) nativeCLIFileRoute(options RawOptions) bool {
	if d.nativeCLI == nil {
		return false
	}
	return options.NativeAssets != nil && len(options.NativeAssets.Bindings) > 0 || d.nativeFiles == nil || !strings.EqualFold(options.Format, "Native") || len(options.Settings) != 0 || !identityEncoding(options.InputEncoding) || !identityEncoding(options.OutputEncoding)
}
func identityEncoding(value string) bool { return value == "" || strings.EqualFold(value, "identity") }

// Both raw and decoded budgets are finite. The byte beyond a bound is detected
// as an error, not accepted as a complete/truncated artifact. EOF is explicit.
type nativeCLIBoundedReader struct {
	ctx     context.Context
	source  io.Reader
	maximum uint64
	count   uint64
	eof     bool
}

func (r *nativeCLIBoundedReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	remaining := r.maximum - r.count
	if r.count > r.maximum {
		return 0, errors.New("clickhouse: native artifact byte budget exceeded")
	}
	if uint64(len(p)) > remaining+1 {
		p = p[:int(remaining+1)]
	}
	n, e := r.source.Read(p)
	r.count += uint64(n)
	if r.count > r.maximum {
		return int(remaining), errors.New("clickhouse: native artifact byte budget exceeded")
	}
	if e == io.EOF {
		r.eof = true
	}
	return n, e
}

type nativeCLIBoundedWriter struct {
	destination    io.Writer
	maximum, count uint64
}

func (w *nativeCLIBoundedWriter) Write(p []byte) (int, error) {
	if uint64(len(p)) > w.maximum-w.count {
		return 0, errors.New("clickhouse: native artifact byte budget exceeded")
	}
	n, e := w.destination.Write(p)
	w.count += uint64(n)
	if e == nil && n != len(p) {
		e = io.ErrShortWrite
	}
	return n, e
}

type nativeCLIDiagnostic struct {
	bytes    []byte
	exceeded bool
}

func (d *nativeCLIDiagnostic) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (64 << 10) - len(d.bytes)
	if remaining < n {
		d.exceeded = true
	}
	if remaining > n {
		remaining = n
	}
	if remaining > 0 {
		d.bytes = append(d.bytes, p[:remaining]...)
	}
	if d.exceeded {
		return n, errors.New("clickhouse: native client diagnostic exceeded 64KiB")
	}
	return n, nil
}
func retainNativeCLIJoin(session *nativeCLITransferSession) error {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		e := session.close(ctx)
		cancel()
		if session.joined() {
			return e
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// runNativeCLI keeps this original session/controller on the request/job stack
// until positive native join. Existing database/transfer task owners therefore
// cannot finish shutdown while a native formatter is merely retained in a map.
func (d *Driver) runNativeCLI(caller context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets, input io.Reader, closeInput func() error, dst io.Writer) (err error) {
	ctx, cancel := cfg.Context(caller)
	defer cancel()
	session, e := d.nativeCLI.open(ctx, cfg, sql, id, settings, assets)
	if session != nil {
		defer func() {
			cancel()
			if err != nil && session.wait != nil {
				d.nativeCLI.kill(cfg, id)
			}
			err = errors.Join(err, retainNativeCLIJoin(session))
		}()
	}
	if e != nil {
		return e
	}
	if session == nil || session.stdin == nil || session.stdout == nil || session.stderr == nil || session.wait == nil {
		return errors.New("clickhouse: native client session was not acquired")
	}
	if closeInput != nil {
		closed := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { _ = closeInput(); close(closed) })
		defer func() {
			if !stop() {
				<-closed
			}
		}()
	}
	done := make(chan error, 3)
	var diagnostic nativeCLIDiagnostic
	copyOne := func(dst io.Writer, src io.Reader, closeInput bool) {
		_, e := io.Copy(dst, src)
		if closeInput {
			e = errors.Join(e, session.stdin.Close())
		}
		if e != nil {
			cancel()
		}
		done <- e
	}
	go copyOne(session.stdin, input, true)
	go copyOne(dst, session.stdout, false)
	go copyOne(&diagnostic, session.stderr, false)
	err = session.wait(ctx)
	if err != nil {
		cancel()
	}
	for range 3 {
		err = errors.Join(err, <-done)
	}
	if diagnostic.exceeded {
		err = errors.Join(err, errors.New("clickhouse: native client diagnostic exceeded 64KiB"))
	}
	if err != nil && len(diagnostic.bytes) != 0 {
		err = errors.Join(err, fmt.Errorf("clickhouse native format error: %s", redactNativeCLIDiagnostic(diagnostic.bytes, cfg, assets)))
	}
	return err
}
func (d *Driver) nativeCLIExport(caller context.Context, cfg model.Config, request RawExportRequest, dst io.Writer) (out RawResult, err error) {
	out.QueryID = rawQueryID(request.Options.QueryID)
	cfg = rawScopedConfig(cfg, request.Database)
	ctx, cancel := cfg.Context(caller)
	defer cancel()
	if err = cfg.Check(); err != nil {
		return
	}
	if err = validateNativeCLISettingsWithAssets(request.Options.Settings, nativeCLIRequestAssets(request.Options)); err != nil {
		return
	}
	format, e := d.nativeCLISelectedFormat(ctx, cfg, request.Options.Format, false)
	if e != nil {
		return out, e
	}
	doc, e := d.connections.parser.Parse(ctx, sqlast.Clickhouse, request.Statement)
	if e != nil {
		return out, e
	}
	if doc == nil || len(doc.Statements) != 1 {
		return out, errors.New("clickhouse: transfer requires exactly one statement")
	}
	sql, e := outputFormatSQL(ctx, d.connections.parser, request.Statement, format)
	if e != nil {
		return out, e
	}
	artifact := &nativeCLIBoundedWriter{destination: dst, maximum: uint64(d.nativeCLI.options.MaxArtifactBytes)}
	count := uint64(0)
	target, finish, abort, e := rawArtifactOutput(ctx, artifact, request.Options.OutputEncoding, &count)
	if e != nil {
		return out, e
	}
	defer abort()
	decoded := &nativeCLIBoundedWriter{destination: target, maximum: uint64(d.nativeCLI.options.MaxDecodedBytes)}
	err = d.runNativeCLI(ctx, cfg, sql, out.QueryID, request.Options.Settings, nativeCLIRequestAssets(request.Options), strings.NewReader(""), nil, decoded)
	if err == nil {
		err = finish()
	}
	out.Bytes = &count
	if err == nil {
		out.Completion = "native-end-of-stream"
	}
	return
}
func (d *Driver) nativeCLIImport(caller context.Context, cfg model.Config, request RawImportRequest, input io.ReadCloser) (out RawResult, err error) {
	out.QueryID = rawQueryID(request.Options.QueryID)
	owned := &rawUploadBody{source: input}
	defer func() {
		err = errors.Join(err, owned.Close())
		if err != nil {
			out.Completion = ""
		}
	}()
	if request.Table == "" {
		return out, errors.New("clickhouse: native import table is required")
	}
	if boolParam(cfg, "__read_only_execution") {
		return out, errors.New("clickhouse: raw import is forbidden by read-only execution")
	}
	cfg = rawScopedConfig(cfg, request.Database)
	ctx, cancel := cfg.Context(caller)
	defer cancel()
	join := joinedNativeFileInput(ctx, owned)
	defer join()
	if err = cfg.Check(); err != nil {
		return
	}
	if err = validateNativeCLISettingsWithAssets(request.Options.Settings, nativeCLIRequestAssets(request.Options)); err != nil {
		return
	}
	format, e := d.nativeCLISelectedFormat(ctx, cfg, request.Options.Format, true)
	if e != nil {
		return out, e
	}
	table := "`" + escapeIdentifier(request.Table) + "`"
	if cfg.Database != nil && *cfg.Database != "" {
		table = "`" + escapeIdentifier(*cfg.Database) + "`." + table
	}
	columns := []string{}
	for _, c := range request.Columns {
		if c == "" {
			return out, errors.New("clickhouse: empty import column")
		}
		columns = append(columns, "`"+escapeIdentifier(c)+"`")
	}
	sql := "INSERT INTO " + table
	if len(columns) > 0 {
		sql += " (" + strings.Join(columns, ",") + ")"
	}
	sql += " FORMAT " + format + "\n"
	artifact := &nativeCLIBoundedReader{ctx: ctx, source: input, maximum: uint64(d.nativeCLI.options.MaxArtifactBytes)}
	var decoded io.Reader = artifact
	switch strings.ToLower(request.Options.InputEncoding) {
	case "", "identity":
	case "gzip":
		reader, e := gzip.NewReader(artifact)
		if e != nil {
			return out, e
		}
		defer reader.Close()
		decoded = reader
	case "zstd":
		reader, e := zstd.NewReader(artifact, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(uint64(d.nativeCLI.options.MaxDecodedBytes)))
		if e != nil {
			return out, e
		}
		defer reader.Close()
		decoded = reader
	default:
		return out, errors.New("clickhouse: unsupported artifact input encoding")
	}
	body := &nativeCLIBoundedReader{ctx: ctx, source: decoded, maximum: uint64(d.nativeCLI.options.MaxDecodedBytes)}
	err = d.runNativeCLI(ctx, cfg, sql, out.QueryID, request.Options.Settings, nativeCLIRequestAssets(request.Options), body, owned.Close, io.Discard)
	out.Bytes = &artifact.count
	if err == nil && (!body.eof || !artifact.eof) {
		err = errors.New("clickhouse: native import ended before complete artifact EOF")
	}
	if err == nil {
		out.Completion = "native-end-of-stream"
	}
	return
}
