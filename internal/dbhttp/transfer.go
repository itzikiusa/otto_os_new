package dbhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/exporter"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbdrivers/model"
	"otto/internal/httpjson"
	"otto/internal/identity"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"time"
)

var exportFormatVariants = []string{"csv", "csv_with_names", "tsv", "tsv_with_names", "json", "ndjson"}

var exportSchema = httpjson.Schema{Name: "ExportReq", Fields: []httpjson.Field{
	textField("statement", true),
	{Name: "format", Kind: httpjson.Enum, Default: true, Variants: exportFormatVariants},
	textField("node", false),
	uintField("max_rows"),
	{Name: "mask", Kind: httpjson.Bool, Nullable: true, Default: true},
}}
var pathExportSchema = httpjson.Schema{Name: "ExportToPathReq", Fields: []httpjson.Field{
	textField("statement", true),
	textField("node", false),
	{Name: "format", Kind: httpjson.Enum, Default: true, Variants: exportFormatVariants},
	textField("local_path", true),
	uintField("max_rows"),
	{Name: "overwrite", Kind: httpjson.Bool, Nullable: true, Default: true},
	{Name: "mask", Kind: httpjson.Bool, Nullable: true, Default: true},
}}
var importSchema = httpjson.Schema{Name: "ImportReq", Fields: []httpjson.Field{
	textField("local_path", true),
	{Name: "format", Kind: httpjson.Enum, Required: true, Variants: []string{"csv", "tsv", "json", "ndjson"}},
	textField("table", true),
	textField("node", false),
	unsignedField("batch_size", 64, "usize", true),
	{Name: "confirm_write", Kind: httpjson.Bool, Default: true},
}}

type exportRequest struct {
	Statement string             `json:"statement"`
	Node      *string            `json:"node"`
	Format    model.ExportFormat `json:"format"`
	LocalPath string             `json:"local_path"`
	MaxRows   *uint64            `json:"max_rows"`
	Overwrite *bool              `json:"overwrite"`
	Mask      *bool              `json:"mask"`
}
type importRequest struct {
	LocalPath    string          `json:"local_path"`
	Format       importer.Format `json:"format"`
	Table        string          `json:"table"`
	Node         *string         `json:"node"`
	BatchSize    *uint64         `json:"batch_size"`
	ConfirmWrite bool            `json:"confirm_write"`
}

func trimmedNode(node *string) *string {
	if node == nil {
		return nil
	}
	value := strings.TrimSpace(*node)
	if value == "" {
		return nil
	}
	return &value
}
func expandHome(path string) (string, error) {
	if strings.HasPrefix(path, "~") && path != "~" && !strings.HasPrefix(path, "~/") {
		return "", core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unsupported home path %q: use ~/… or an absolute path", path)}
	}
	home, found := os.LookupEnv("HOME")
	if !found {
		home, found = os.LookupEnv("USERPROFILE")
	}
	if found {
		if path == "~" {
			return home, nil
		}
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			return strings.TrimRight(home, "/") + "/" + rest, nil
		}
	}
	return path, nil
}
func formatExtension(format model.ExportFormat) string {
	switch format {
	case model.CSV, model.CSVWithNames:
		return "csv"
	case model.TSV, model.TSVWithNames:
		return "tsv"
	case model.NDJSON:
		return "ndjson"
	default:
		return "json"
	}
}
func formatContentType(format model.ExportFormat) string {
	switch format {
	case model.CSV, model.CSVWithNames:
		return "text/csv; charset=utf-8"
	case model.TSV, model.TSVWithNames:
		return "text/tab-separated-values; charset=utf-8"
	case model.NDJSON:
		return "application/x-ndjson; charset=utf-8"
	default:
		return "application/json; charset=utf-8"
	}
}
func resolveExportDestination(path string, format model.ExportFormat) (string, error) {
	expanded, e := expandHome(path)
	if e != nil {
		return "", e
	}
	if info, e := os.Stat(expanded); e == nil && info.IsDir() {
		return filepath.Join(expanded, "export."+formatExtension(format)), nil
	}
	parent := filepath.Dir(expanded)
	if parent != "." && parent != "" {
		if e = os.MkdirAll(parent, 0755); e != nil {
			return "", core.Error{Kind: core.Invalid, Detail: "create local dir: " + e.Error()}
		}
	}
	return expanded, nil
}
func (h *handler) transfer(w http.ResponseWriter, r *http.Request, id, action string, user identity.User) {
	ctx := r.Context()
	db := h.o.DB
	request := exportRequest{Format: model.CSV}
	var input importRequest
	if action == "import" {
		if !decodeRequest(w, r, importSchema, &input) {
			return
		}
	} else {
		schema := exportSchema
		if action == "export-to-path" {
			schema = pathExportSchema
		}
		if !decodeRequest(w, r, schema, &request) {
			return
		}
	}
	connection, e := db.GetConnection(ctx, id)
	if e == nil {
		e = h.policy.connectionRole(ctx, user, connection, auth.Editor)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	if action == "export" {
		request.Node = trimmedNode(request.Node)
		if e = db.GuardExport(ctx, id, user.ID, request.Statement, request.Node); e != nil {
			problem(w, r, e)
			return
		}
		format := request.Format
		if format == "" || format == model.CSV {
			format = model.CSVWithNames
		}
		contentType := formatContentType(format)
		disposition := fmt.Sprintf(`attachment; filename="export.%s"`, formatExtension(format))
		h.browserExport(w, r, id, user.ID, request, format, contentType, disposition)
		return
	}
	if action == "import" {
		if strings.TrimSpace(input.LocalPath) == "" || strings.TrimSpace(input.Table) == "" {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "local_path and table are required"})
			return
		}
	} else if strings.TrimSpace(request.LocalPath) == "" {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "local_path is required"})
		return
	}
	if e = db.RequireLocalPathAccess(ctx, id, user.ID); e != nil {
		problem(w, r, e)
		return
	}
	if action == "import" {
		path, e := expandHome(input.LocalPath)
		if e != nil {
			problem(w, r, e)
			return
		}
		batch := uint64(500)
		if input.BatchSize != nil {
			batch = max(1, min(5000, *input.BatchSize))
		}
		confirm := input.ConfirmWrite && !auth.RequestIsAgent(ctx)
		input.Node = trimmedNode(input.Node)
		run := auth.CarryRequestCredential(ctx, context.WithoutCancel(ctx))
		done := make(chan map[string]any, 1)
		go func() {
			counts, e := db.ImportFromPathInNode(run, id, user.ID, path, input.Format, input.Table, input.Node, int(batch), confirm)
			if e != nil {
				done <- map[string]any{"error": e.Error()}
			} else {
				done <- map[string]any{"done": true, "rows": counts.Rows, "batches": counts.Batches}
			}
		}()
		startNDJSON(w, ctx)
		select {
		case <-ctx.Done():
			return
		case line := <-done:
			_ = writeNDJSON(w, line)
		}
		return
	}
	dest, e := resolveExportDestination(request.LocalPath, request.Format)
	if e != nil {
		problem(w, r, e)
		return
	}
	if request.Overwrite != nil && !*request.Overwrite {
		if _, statErr := os.Stat(dest); statErr == nil {
			startNDJSON(w, ctx)
			_ = writeNDJSON(w, map[string]any{"error": fmt.Sprintf("file_exists: '%s' already exists", dest)})
			return
		}
	}
	request.Node = trimmedNode(request.Node)
	run := auth.CarryRequestCredential(ctx, context.WithoutCancel(ctx))
	if request.Mask != nil && *request.Mask {
		run = exporter.WithMaskContext(run, true)
	}
	done := make(chan map[string]any, 1)
	go func() {
		counts, duration, e := db.ExportToPath(run, id, user.ID, request.Statement, request.Node, request.Format, request.MaxRows, dest)
		if e != nil {
			done <- map[string]any{"error": e.Error()}
		} else {
			done <- map[string]any{"done": true, "local_path": dest, "rows": counts.Rows, "bytes": counts.Bytes, "duration_ms": duration}
		}
	}()
	startNDJSON(w, ctx)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case line := <-done:
			_ = writeNDJSON(w, line)
			return
		case <-ticker.C:
			var size int64
			if info, e := os.Stat(dest); e == nil {
				size = info.Size()
			}
			if e = writeNDJSON(w, map[string]any{"bytes": size}); e != nil {
				return
			}
		}
	}
}
func startNDJSON(w http.ResponseWriter, ctx context.Context) {
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	telemetryrequest.ResponseReady(ctx, 200)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}
func writeNDJSON(w http.ResponseWriter, value any) error {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(value); e != nil {
		return e
	}
	data := out.Bytes()
	n, e := w.Write(data)
	if e != nil {
		return e
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}
func (h *handler) browserExport(w http.ResponseWriter, r *http.Request, id, user string, request exportRequest, format model.ExportFormat, contentType, disposition string) {
	stream, cancel := context.WithCancel(r.Context())
	defer cancel()
	writer, chunks := exporter.NewChannelWriter(stream)
	if request.Mask != nil && *request.Mask {
		writer.WithMasked(true)
	}
	var maxRows *uint64
	if request.MaxRows != nil && *request.MaxRows > 0 {
		v := *request.MaxRows
		maxRows = &v
	}
	run := auth.CarryRequestCredential(r.Context(), context.WithoutCancel(r.Context()))
	done := make(chan error, 1)
	go func() {
		_, _, e := h.o.DB.ExportToWriter(run, id, user, request.Statement, request.Node, format, maxRows, writer)
		closeErr := writer.Close()
		if e == nil {
			e = closeErr
		}
		done <- e
	}()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(200)
	telemetryrequest.ResponseReady(r.Context(), 200)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case chunk, open := <-chunks:
			if !open {
				if e := <-done; e != nil {
					panic(http.ErrAbortHandler)
				}
				return
			}
			for len(chunk) > 0 {
				n, e := w.Write(chunk)
				if e != nil {
					return
				}
				if n <= 0 || n > len(chunk) {
					return
				}
				chunk = chunk[n:]
			}
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
	}
}
