package clickhousetransferhttp

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"otto/internal/core"
	"strings"

	"otto/internal/aws"
	transfer "otto/internal/clickhousetransfer"
	"otto/internal/dbdrivers/rawtransfer"
	"otto/internal/httpjson"
)

type Format struct {
	Name   string `json:"name"`
	Input  bool   `json:"input"`
	Output bool   `json:"output"`
}
type FileFormatCapability struct {
	Name            string   `json:"name"`
	Input           bool     `json:"input"`
	Output          bool     `json:"output"`
	InputEncodings  []string `json:"input_encodings"`
	OutputEncodings []string `json:"output_encodings"`
	Settings        bool     `json:"settings"`
}
type Capabilities struct {
	FileFormats   []FileFormatCapability `json:"file_formats"`
	Transport     string                 `json:"transport"`
	Import        bool                   `json:"import"`
	Export        bool                   `json:"export"`
	NativeBlocks  bool                   `json:"native_blocks"`
	NativeFormats bool                   `json:"native_formats"`
	Framing       bool                   `json:"framing"`
	Reasons       []string               `json:"reasons"`
}
type Result struct {
	Bytes      *uint64 `json:"bytes"`
	Rows       *uint64 `json:"rows"`
	QueryID    string  `json:"query_id"`
	Completion string  `json:"completion"`
}

func resultDTO(r rawtransfer.RawResult) Result {
	return Result{r.Bytes, r.Rows, r.QueryID, r.Completion}
}

// Endpoint contains sensitive incoming URL/header data. It is never echoed or
// included in job snapshots, logs or an error response.
type Endpoint struct {
	Kind        string            `json:"kind"`
	URL         string            `json:"url"`
	Method      string            `json:"method"`
	Headers     map[string]string `json:"headers"`
	AccountID   string            `json:"account_id"`
	Bucket      string            `json:"bucket"`
	Key         string            `json:"key"`
	Region      *string           `json:"region"`
	Mode        string            `json:"mode"`
	PathStyle   bool              `json:"path_style"`
	ExpiresIn   uint64            `json:"expires_in"`
	MaxBytes    uint64            `json:"max_bytes"`
	LocalPath   string            `json:"local_path"`
	Overwrite   bool              `json:"overwrite"`
	ContentType *string           `json:"content_type"`
}
type Request struct {
	Database       string                       `json:"database"`
	Table          string                       `json:"table"`
	Columns        []string                     `json:"columns"`
	Statement      string                       `json:"statement"`
	Format         string                       `json:"format"`
	Settings       map[string]string            `json:"settings"`
	NativeAssets   *rawtransfer.NativeCLIAssets `json:"native_assets"`
	InputEncoding  string                       `json:"input_encoding"`
	OutputEncoding string                       `json:"output_encoding"`
	ConfirmWrite   bool                         `json:"confirm_write"`
	Source         *Endpoint                    `json:"source"`
	Destination    *Endpoint                    `json:"destination"`
}

func (q Request) options() rawtransfer.RawOptions {
	return rawtransfer.RawOptions{Format: q.Format, Settings: q.Settings, NativeAssets: rawtransfer.CopyNativeCLIAssets(q.NativeAssets), InputEncoding: q.InputEncoding, OutputEncoding: q.OutputEncoding}
}
func (q Request) importRequest() rawtransfer.RawImportRequest {
	return rawtransfer.RawImportRequest{Database: q.Database, Table: q.Table, Columns: q.Columns, Options: q.options()}
}
func (q Request) exportRequest() rawtransfer.RawExportRequest {
	return rawtransfer.RawExportRequest{Database: q.Database, Statement: q.Statement, Options: q.options()}
}
func (e Endpoint) signed() aws.S3SignedURL {
	return aws.S3SignedURL{URL: e.URL, Method: e.Method, Headers: e.Headers}
}
func (e Endpoint) object() transfer.S3Object {
	return transfer.S3Object{AccountID: e.AccountID, Bucket: e.Bucket, Key: e.Key, Region: e.Region, PathStyle: e.PathStyle, Headers: e.Headers, ExpiresIn: e.ExpiresIn}
}
func (e Endpoint) destination() transfer.S3Destination {
	return transfer.S3Destination{S3Object: e.object(), Mode: transfer.S3UploadMode(e.Mode), Overwrite: e.Overwrite, ContentType: e.ContentType}
}
func text(name string) httpjson.Field {
	return httpjson.Field{Name: name, Kind: httpjson.String, Default: true}
}
func endpointSchema() httpjson.Schema {
	fields := []httpjson.Field{{Name: "kind", Kind: httpjson.String, Required: true}}
	for _, name := range []string{"url", "method", "account_id", "bucket", "key", "mode", "local_path"} {
		fields = append(fields, text(name))
	}
	for _, name := range []string{"region", "content_type"} {
		fields = append(fields, httpjson.Field{Name: name, Kind: httpjson.String, Nullable: true, Default: true})
	}
	for _, name := range []string{"path_style", "overwrite"} {
		fields = append(fields, httpjson.Field{Name: name, Kind: httpjson.Bool, Default: true})
	}
	for _, name := range []string{"expires_in", "max_bytes"} {
		fields = append(fields, httpjson.Field{Name: name, Kind: httpjson.Uint64, Default: true})
	}
	fields = append(fields, httpjson.Field{Name: "headers", Kind: httpjson.Value, Default: true})
	return httpjson.Schema{Name: "TransferEndpoint", Fields: fields}
}
func nativeAssetsSchema() httpjson.Schema {
	binding := httpjson.Schema{Name: "NativeCLIAssetBinding", Fields: []httpjson.Field{{Name: "setting", Kind: httpjson.String, Required: true}, {Name: "value", Kind: httpjson.String, Required: true}, {Name: "location", Kind: httpjson.String, Required: true}}}
	return httpjson.Schema{Name: "NativeCLIAssets", Fields: []httpjson.Field{{Name: "bindings", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &binding}, Default: true}}}
}
func requestSchema() httpjson.Schema {
	endpoint := endpointSchema()
	assets := nativeAssetsSchema()
	fields := []httpjson.Field{{Name: "database", Kind: httpjson.String, Required: true}, {Name: "format", Kind: httpjson.String, Required: true}}
	for _, name := range []string{"table", "statement", "input_encoding", "output_encoding"} {
		fields = append(fields, text(name))
	}
	fields = append(fields, httpjson.Field{Name: "columns", Kind: httpjson.Array, Element: &httpjson.Field{Kind: httpjson.String}, Default: true}, httpjson.Field{Name: "settings", Kind: httpjson.Value, Default: true}, httpjson.Field{Name: "confirm_write", Kind: httpjson.Bool, Default: true})
	for _, name := range []string{"source", "destination"} {
		fields = append(fields, httpjson.Field{Name: name, Kind: httpjson.Struct, Schema: &endpoint, Nullable: true, Default: true})
	}
	fields = append(fields, httpjson.Field{Name: "native_assets", Kind: httpjson.Struct, Schema: &assets, Nullable: true, Default: true})
	return httpjson.Schema{Name: "ClickHouseTransferRequest", Fields: fields}
}
func exactFields(raw []byte, schema httpjson.Schema) error {
	var values map[string]json.RawMessage
	if e := json.Unmarshal(raw, &values); e != nil {
		return e
	}
	allowed := map[string]httpjson.Field{}
	for _, field := range schema.Fields {
		allowed[field.Name] = field
	}
	for key, value := range values {
		field, ok := allowed[key]
		if !ok {
			return invalid("unknown transfer field")
		}
		if field.Kind == httpjson.Array && field.Element != nil && field.Element.Schema != nil && string(value) != "null" {
			var rows []json.RawMessage
			if e := json.Unmarshal(value, &rows); e != nil {
				return e
			}
			for _, row := range rows {
				if e := exactFields(row, *field.Element.Schema); e != nil {
					return e
				}
			}
		}
		if field.Schema != nil && string(value) != "null" {
			if e := exactFields(value, *field.Schema); e != nil {
				return e
			}
		}
	}
	return nil
}
func decodeBytes(raw []byte) (Request, error) {
	schema := requestSchema()
	fields, rejection := httpjson.Parse(raw, schema)
	if rejection != nil {
		return Request{}, invalid(rejection.Message)
	}
	if e := exactFields(raw, schema); e != nil {
		return Request{}, e
	}
	canonical, e := json.Marshal(fields)
	if e != nil {
		return Request{}, invalid("invalid transfer JSON")
	}
	var q Request
	if json.Unmarshal(canonical, &q) != nil {
		return q, invalid("transfer settings and headers must have string values")
	}
	var originals map[string]json.RawMessage
	_ = json.Unmarshal(raw, &originals)
	for _, name := range []string{"source", "destination"} {
		endpoint := q.Source
		if name == "destination" {
			endpoint = q.Destination
		}
		if endpoint == nil {
			continue
		}
		allowed := map[string]bool{"kind": true}
		switch endpoint.Kind {
		case "url":
			for _, key := range []string{"url", "method", "headers"} {
				allowed[key] = true
			}
		case "s3":
			for _, key := range []string{"account_id", "bucket", "key", "region", "mode", "path_style", "headers", "expires_in", "max_bytes", "overwrite", "content_type"} {
				allowed[key] = true
			}
		case "local_path":
			allowed["local_path"] = true
			allowed["overwrite"] = true
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(originals[name], &fields)
		for key := range fields {
			if !allowed[key] {
				return q, invalid("field does not belong to selected endpoint kind")
			}
		}
	}
	return q, nil
}
func decode(w http.ResponseWriter, r *http.Request) (Request, error) {
	media, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || (media != "application/json" && !(strings.HasPrefix(media, "application/") && strings.HasSuffix(media, "+json"))) {
		return Request{}, core.Error{Kind: core.UnsupportedMedia, Detail: "Content-Type application/json is required"}
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, httpjson.DefaultBodyLimit+1))
	if e != nil {
		return Request{}, invalid("could not read transfer request")
	}
	if len(raw) > httpjson.DefaultBodyLimit {
		return Request{}, core.Error{Kind: core.PayloadTooLarge, Detail: "transfer request exceeds JSON body limit"}
	}
	return decodeBytes(raw)
}
func (q Request) validate(importing bool) error {
	if q.NativeAssets != nil {
		if e := rawtransfer.ValidateNativeCLIAssets(q.Settings, *q.NativeAssets); e != nil && !errors.Is(e, rawtransfer.ErrNativeCLIServerAsset) {
			return invalid("invalid explicit native format assets")
		}
	}
	if e := rawtransfer.ValidateTransferSettings(q.Settings); e != nil {
		return invalid("invalid or service-owned transfer setting")
	}
	if q.Database == "" || q.Format == "" {
		return invalid("database and format are required")
	}
	if importing {
		if q.Table == "" || q.Source == nil || q.Destination != nil || q.Statement != "" || q.OutputEncoding != "" {
			return invalid("import requires table and source only")
		}
	} else {
		if q.Statement == "" || q.Destination == nil || q.Source != nil || q.Table != "" || len(q.Columns) > 0 || q.InputEncoding != "" {
			return invalid("export requires statement and destination only")
		}
	}
	encoding := q.OutputEncoding
	if importing {
		encoding = q.InputEncoding
	}
	if encoding != "" && encoding != "identity" && encoding != "gzip" && encoding != "zstd" {
		return invalid("encoding must be identity, gzip or zstd")
	}
	endpoint := q.Destination
	if importing {
		endpoint = q.Source
	}
	switch endpoint.Kind {
	case "url":
		method := "PUT"
		if importing {
			method = "GET"
		}
		if endpoint.Method != method || endpoint.URL == "" {
			return invalid("URL method must match transfer direction")
		}
		u, e := urlParse(endpoint.URL)
		if e != nil || u == nil {
			return invalid("invalid transfer URL")
		}
	case "s3":
		if (endpoint.Mode == "presigned-get" || endpoint.Mode == "presigned-put") && (endpoint.ExpiresIn > 604800) {
			return invalid("presigned lifetime must be at most604800 seconds (zero uses account default)")
		}
		if endpoint.AccountID == "" || endpoint.Bucket == "" || endpoint.Key == "" {
			return invalid("S3 account_id, bucket and key are required")
		}
		if importing {
			if endpoint.Mode != "presigned-get" && endpoint.Mode != "cli-managed" {
				return invalid("invalid S3 source mode")
			}
			if endpoint.MaxBytes == 0 {
				return invalid("S3 source requires positive max_bytes")
			}
		} else if endpoint.Mode != "presigned-put" && endpoint.Mode != "cli-managed" {
			return invalid("invalid S3 destination mode")
		}
	case "local_path":
		if endpoint.LocalPath == "" {
			return invalid("local_path is required")
		}
	case "download":
		if importing {
			return invalid("download is an export destination")
		}
	case "upload":
		if !importing {
			return invalid("upload is an import source")
		}
	default:
		return invalid("invalid transfer endpoint kind")
	}
	return nil
}

func capabilitiesDTO(c rawtransfer.RawCapabilities) Capabilities {
	out := Capabilities{Transport: c.Transport, Import: c.Import, Export: c.Export, NativeBlocks: c.NativeBlocks, NativeFormats: c.NativeFormats, Framing: c.Framing, Reasons: append([]string{}, c.Reasons...), FileFormats: []FileFormatCapability{}}
	for _, f := range c.FileFormats {
		out.FileFormats = append(out.FileFormats, FileFormatCapability{Name: f.Name, Input: f.Input, Output: f.Output, InputEncodings: append([]string{}, f.InputEncodings...), OutputEncodings: append([]string{}, f.OutputEncodings...), Settings: f.Settings})
	}
	return out
}
