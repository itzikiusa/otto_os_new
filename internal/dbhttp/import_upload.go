package dbhttp

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/dbdrivers/importer"
	"otto/internal/dbviewer"
	"otto/internal/identity"
	"strconv"
	"strings"
)

const importUploadMultipartOverhead int64 = 1 << 20
const importUploadFieldMaxBytes int64 = 4096

var importUploadMaxBytes int64 = dbviewer.ImportMaxBytes

type importUploadParams struct {
	format       importer.Format
	table        string
	node         *string
	batchSize    int
	confirmWrite bool
}

func importUploadTooLarge(maxBytes int64) error {
	if maxBytes >= 1024*1024 && maxBytes%(1024*1024) == 0 {
		return core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("import upload exceeds the %d MiB limit", maxBytes/(1024*1024))}
	}
	return core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("import upload exceeds the %d-byte limit", maxBytes)}
}

func isMaxBytesError(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func parseImportUploadParams(lookup func(string) (string, bool)) (importUploadParams, error) {
	rawFormat, _ := lookup("format")
	format := importer.Format(strings.ToLower(strings.TrimSpace(rawFormat)))
	switch format {
	case importer.CSV, importer.TSV, importer.JSON, importer.NDJSON:
	case "":
		return importUploadParams{}, core.Error{Kind: core.Invalid, Detail: "format is required"}
	default:
		return importUploadParams{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unsupported import format %q", rawFormat)}
	}
	rawTable, _ := lookup("table")
	table := strings.TrimSpace(rawTable)
	if table == "" {
		return importUploadParams{}, core.Error{Kind: core.Invalid, Detail: "table is required"}
	}
	batch := uint64(500)
	if rawBatch, ok := lookup("batch_size"); ok && strings.TrimSpace(rawBatch) != "" {
		parsed, err := strconv.ParseUint(strings.TrimSpace(rawBatch), 10, 64)
		if err != nil {
			return importUploadParams{}, core.Error{Kind: core.Invalid, Detail: "batch_size must be a positive integer"}
		}
		batch = max(1, min(5000, parsed))
	}
	confirmWrite := false
	if rawConfirm, ok := lookup("confirm_write"); ok && strings.TrimSpace(rawConfirm) != "" {
		parsed, err := strconv.ParseBool(strings.TrimSpace(rawConfirm))
		if err != nil {
			return importUploadParams{}, core.Error{Kind: core.Invalid, Detail: "confirm_write must be a boolean"}
		}
		confirmWrite = parsed
	}
	var node *string
	if rawNode, ok := lookup("node"); ok {
		node = trimmedNode(&rawNode)
	}
	return importUploadParams{
		format:       format,
		table:        table,
		node:         node,
		batchSize:    int(batch),
		confirmWrite: confirmWrite,
	}, nil
}

func (h *handler) importUpload(w http.ResponseWriter, r *http.Request, id string, user identity.User) {
	ctx := r.Context()
	db := h.o.DB
	connection, e := db.GetConnection(ctx, id)
	if e == nil {
		e = h.policy.connectionRole(ctx, user, connection, auth.Editor)
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	query := r.URL.Query()
	queryLookup := func(key string) (string, bool) {
		values, ok := query[key]
		if !ok || len(values) == 0 {
			return "", false
		}
		return values[0], true
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	maxBytes := importUploadMaxBytes
	if maxBytes <= 0 {
		maxBytes = dbviewer.ImportMaxBytes
	}

	var tmpPath string
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	var params importUploadParams
	if mediaType == "multipart/form-data" {
		if r.Body == nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "import file is required"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes+importUploadMultipartOverhead)
		mr, err := r.MultipartReader()
		if err != nil {
			if isMaxBytesError(err) {
				problem(w, r, importUploadTooLarge(maxBytes))
				return
			}
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "invalid multipart upload: " + err.Error()})
			return
		}
		formFields := map[string]string{}
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				if isMaxBytesError(err) {
					problem(w, r, importUploadTooLarge(maxBytes))
					return
				}
				problem(w, r, core.Error{Kind: core.Invalid, Detail: "read multipart upload: " + err.Error()})
				return
			}
			if part.FileName() != "" || part.FormName() == "file" {
				if tmpPath != "" {
					_ = part.Close()
					problem(w, r, core.Error{Kind: core.Invalid, Detail: "only one import file may be uploaded per request"})
					return
				}
				tmp, err := os.CreateTemp("", "otto-import-*")
				if err != nil {
					_ = part.Close()
					problem(w, r, core.Error{Kind: core.Internal, Detail: "create temp import file: " + err.Error()})
					return
				}
				tmpPath = tmp.Name()
				written, copyErr := io.Copy(tmp, io.LimitReader(part, maxBytes+1))
				closePartErr := part.Close()
				closeTmpErr := tmp.Close()
				if isMaxBytesError(copyErr) || written > maxBytes {
					problem(w, r, importUploadTooLarge(maxBytes))
					return
				}
				if copyErr != nil {
					problem(w, r, core.Error{Kind: core.Invalid, Detail: "read upload file: " + copyErr.Error()})
					return
				}
				if closePartErr != nil {
					problem(w, r, core.Error{Kind: core.Invalid, Detail: "read upload file: " + closePartErr.Error()})
					return
				}
				if closeTmpErr != nil {
					problem(w, r, core.Error{Kind: core.Internal, Detail: "write temp import file: " + closeTmpErr.Error()})
					return
				}
				continue
			}
			name := part.FormName()
			raw, readErr := io.ReadAll(io.LimitReader(part, importUploadFieldMaxBytes+1))
			_ = part.Close()
			if isMaxBytesError(readErr) {
				problem(w, r, importUploadTooLarge(maxBytes))
				return
			}
			if readErr != nil {
				problem(w, r, core.Error{Kind: core.Invalid, Detail: "read multipart field: " + readErr.Error()})
				return
			}
			if int64(len(raw)) > importUploadFieldMaxBytes {
				problem(w, r, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("multipart field %q is too large", name)})
				return
			}
			if name != "" {
				formFields[name] = string(raw)
			}
		}
		if tmpPath == "" {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "import file is required"})
			return
		}
		params, e = parseImportUploadParams(func(key string) (string, bool) {
			if value, ok := queryLookup(key); ok {
				return value, true
			}
			value, ok := formFields[key]
			return value, ok
		})
		if e != nil {
			problem(w, r, e)
			return
		}
	} else {
		params, e = parseImportUploadParams(queryLookup)
		if e != nil {
			problem(w, r, e)
			return
		}
		if r.Body == nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "import file is required"})
			return
		}
		limited := http.MaxBytesReader(w, r.Body, maxBytes)
		tmp, err := os.CreateTemp("", "otto-import-*")
		if err != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "create temp import file: " + err.Error()})
			return
		}
		tmpPath = tmp.Name()
		_, copyErr := io.Copy(tmp, limited)
		closeErr := tmp.Close()
		if isMaxBytesError(copyErr) {
			problem(w, r, importUploadTooLarge(maxBytes))
			return
		}
		if copyErr != nil {
			problem(w, r, core.Error{Kind: core.Invalid, Detail: "read upload body: " + copyErr.Error()})
			return
		}
		if closeErr != nil {
			problem(w, r, core.Error{Kind: core.Internal, Detail: "write temp import file: " + closeErr.Error()})
			return
		}
	}

	counts, e := db.ImportFromUpload(ctx, id, user.ID, tmpPath, params.format, params.table, params.node, params.batchSize, params.confirmWrite)
	if e != nil {
		var ce core.Error
		if errors.As(e, &ce) && ce.Kind == core.Conflict && strings.HasPrefix(ce.Detail, dbviewer.WriteBlockedPrefix) {
			writeJSON(w, r, ce.Status(), core.Problem{Code: ce.Code(), Message: ce.Detail})
			return
		}
		problem(w, r, e)
		return
	}
	if params.confirmWrite && !auth.RequestIsAgent(ctx) && connection.IsWriteGuarded() && h.o.OnConfirmedWrite != nil {
		go h.o.OnConfirmedWrite(user, connection, fmt.Sprintf("import %d row(s) in %d batch(es) → %s", counts.Rows, counts.Batches, params.table))
	}
	writeJSON(w, r, 200, map[string]any{"done": true, "rows": counts.Rows, "batches": counts.Batches})
}
