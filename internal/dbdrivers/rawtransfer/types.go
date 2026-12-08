package rawtransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"

	"otto/internal/dbdrivers/model"
)

// Driver defines the driver-neutral raw format transfer contract used by
// dbviewer, clickhousetransfer, and HTTP adapters without coupling them to a
// concrete wire driver such as ch-go.
type Driver interface {
	DiscoverFormats(context.Context, model.Config) ([]FormatInfo, error)
	RawCapabilities(context.Context, model.Config) (RawCapabilities, error)
	RawImport(context.Context, model.Config, RawImportRequest, io.ReadCloser) (RawResult, error)
	RawExport(context.Context, model.Config, RawExportRequest, io.Writer) (RawResult, error)
}

type FormatInfo struct {
	Name          string
	Input, Output bool
}

type FileFormatCapability struct {
	Name                            string
	Input, Output                   bool
	InputEncodings, OutputEncodings []string
	Settings                        bool
}

type RawCapabilities struct {
	FileFormats                                          []FileFormatCapability
	Transport                                            string
	Import, Export, NativeBlocks, NativeFormats, Framing bool
	Reasons                                              []string
}

type RawOptions struct {
	Format                        string
	Settings                      map[string]string
	NativeAssets                  *NativeCLIAssets
	InputEncoding, OutputEncoding string
	QueryID                       string
}

type RawImportRequest struct {
	Database string
	Table    string
	Columns  []string
	Options  RawOptions
}

type RawExportRequest struct {
	Database  string
	Statement string
	Options   RawOptions
}

type RawResult struct {
	Bytes      *uint64
	Rows       *uint64
	QueryID    string
	Completion string
}

type NativeFileLimits struct {
	MaxColumns, MaxRowsPerBlock, MaxElements, MaxAllocationBytes int
	MaxBytes                                                     int64
}

type NativeCLITransferOptions struct {
	Binary, SHA256, SpoolDirectory         string
	MaxArtifactBytes, MaxDecodedBytes      int64
	QualifiedFormats                       []FormatInfo
	TLSQualified, ManagedReadonlyQualified bool
	selectedCatalog                        bool
}

func MarkSelectedCatalog(o *NativeCLITransferOptions) {
	if o != nil {
		o.selectedCatalog = true
	}
}

func (o NativeCLITransferOptions) UsesSelectedCatalog() bool { return o.selectedCatalog }

type NativeCLIAssets struct {
	Bindings []NativeCLIAssetBinding `json:"bindings,omitempty"`
}

type NativeCLIAssetBinding struct {
	Setting  string                 `json:"setting"`
	Value    string                 `json:"value"`
	Location NativeCLIAssetLocation `json:"location"`
}

type NativeCLIAssetLocation string

const (
	NativeCLIClientFile      NativeCLIAssetLocation = "client-file"
	NativeCLIClientOutput    NativeCLIAssetLocation = "client-output"
	NativeCLIClientDirectory NativeCLIAssetLocation = "client-directory"
	NativeCLIClientURL       NativeCLIAssetLocation = "client-url"
	NativeCLIServerAsset     NativeCLIAssetLocation = "server"
)

func (NativeCLIAssets) String() string     { return "NativeCLIAssets{private}" }
func (a NativeCLIAssets) GoString() string { return a.String() }

var ErrNativeCLIServerAsset = errors.New("native client format asset requires server-side evaluation")

func CopyNativeCLIAssets(assets *NativeCLIAssets) *NativeCLIAssets {
	if assets == nil {
		return nil
	}
	return &NativeCLIAssets{Bindings: append([]NativeCLIAssetBinding(nil), assets.Bindings...)}
}

func NativeCLIAssetsUseHost(assets *NativeCLIAssets) bool {
	if assets == nil {
		return false
	}
	for _, binding := range assets.Bindings {
		if binding.Location != NativeCLIServerAsset {
			return true
		}
	}
	return false
}

func validNativeCLIText(value string) bool {
	return value != "" && !strings.ContainsAny(value, "\x00\r\n")
}

func ValidateNativeCLIAssets(settings map[string]string, assets NativeCLIAssets) error {
	if err := ValidateTransferSettings(settings); err != nil {
		return err
	}
	bindings := map[string]NativeCLIAssetBinding{}
	for _, binding := range assets.Bindings {
		key := strings.ToLower(strings.TrimSpace(binding.Setting))
		if key == "" || !validNativeCLIText(binding.Value) {
			return errors.New("invalid native client asset binding")
		}
		if _, duplicate := bindings[key]; duplicate {
			return fmt.Errorf("duplicate native client asset binding for %s", key)
		}
		switch binding.Location {
		case NativeCLIClientFile, NativeCLIClientOutput, NativeCLIClientDirectory, NativeCLIClientURL, NativeCLIServerAsset:
		default:
			return fmt.Errorf("unsupported native client asset location %q", binding.Location)
		}
		bindings[key] = binding
	}
	for key, binding := range bindings {
		if value, ok := settings[key]; !ok || value != binding.Value {
			return fmt.Errorf("native client asset binding %s must match its setting value", key)
		}
		if binding.Location == NativeCLIServerAsset {
			return fmt.Errorf("%w: %s", ErrNativeCLIServerAsset, key)
		}
	}
	source := "file"
	if value, ok := settings["format_schema_source"]; ok {
		source = value
	}
	for rawKey, value := range settings {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if !(strings.HasPrefix(key, "input_format_") || strings.HasPrefix(key, "output_format_") || strings.HasPrefix(key, "format_")) {
			return errors.New("native client accepts scalar format settings only")
		}
		var expected NativeCLIAssetLocation
		switch key {
		case "format_schema":
			expected = NativeCLIClientFile
			if rawKey == key && value != "" {
				switch source {
				case "file":
				case "string":
					expected = ""
				case "query":
					return ErrNativeCLIServerAsset
				default:
					return errors.New("invalid native client schema source")
				}
			}
		case "format_template_row", "format_template_resultset", "format_avro_schema_registry_file":
			expected = NativeCLIClientFile
		case "format_schema_path":
			expected = NativeCLIClientDirectory
		case "output_format_schema", "input_format_record_errors_file_path", "output_format_protobuf_schema_output_file":
			expected = NativeCLIClientOutput
		case "format_avro_schema_registry_url":
			expected = NativeCLIClientURL
		}
		binding, selected := bindings[key]
		if expected == "" || value == "" {
			if selected {
				return errors.New("native client asset selection does not describe an external asset")
			}
			continue
		}
		if !selected || binding.Location != expected {
			return fmt.Errorf("native client setting %s requires an explicit %s selection", key, expected)
		}
		if !validNativeCLIText(value) {
			return errors.New("invalid native client asset text")
		}
		if expected == NativeCLIClientURL {
			address, err := url.Parse(value)
			if err != nil || address.Host == "" || (!strings.EqualFold(address.Scheme, "http") && !strings.EqualFold(address.Scheme, "https")) {
				return errors.New("native client registry requires an absolute HTTP or HTTPS URL")
			}
		} else {
			path := value
			if key == "format_schema" {
				path, _, _ = strings.Cut(value, ":")
			}
			if !filepath.IsAbs(path) {
				return errors.New("native client local asset selection requires an absolute path")
			}
		}
	}
	return nil
}

func ValidateTransferSettings(settings map[string]string) error {
	forbidden := map[string]bool{}
	for _, key := range []string{"replace_running_query", "replace_running_query_max_wait_ms", "query", "default_format", "role", "roles", "profile", "session_check", "access_token", "jwt", "jwt_token", "readonly", "allow_ddl", "allow_introspection_functions", "database", "user", "password", "query_id", "session_id", "session_timeout", "session_timezone", "quota_key", "max_execution_time", "timeout_overflow_mode", "max_result_rows", "result_overflow_mode", "log_queries", "log_query_settings", "send_profile_events", "framing_output_format", "compress", "decompress", "enable_http_compression", "stacktrace", "wait_end_of_query", "buffer_size"} {
		forbidden[key] = true
	}
	for key := range settings {
		lower := strings.ToLower(key)
		if key == "" || strings.HasPrefix(key, "__") || forbidden[lower] {
			return fmt.Errorf("clickhouse: transfer setting %q is service-owned", key)
		}
		for _, c := range key {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
				return fmt.Errorf("clickhouse: invalid transfer setting name")
			}
		}
		for _, prefix := range []string{"param_", "http_", "auth", "send_logs_", "s3_", "aws_", "azure_", "x_clickhouse_"} {
			if strings.HasPrefix(lower, prefix) {
				return fmt.Errorf("clickhouse: transfer setting %q is service-owned", key)
			}
		}
	}
	return nil
}
