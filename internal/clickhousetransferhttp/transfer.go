package clickhousetransferhttp

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"otto/internal/auth"
	transfer "otto/internal/clickhousetransfer"
	"otto/internal/core"
	"otto/internal/dbdrivers/rawtransfer"
)

func urlParse(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, invalid("invalid transfer URL")
	}
	return u, nil
}
func (h *handler) transfer(w http.ResponseWriter, r *http.Request, rt route, actor auth.Context) {
	q, e := decode(w, r)
	if e != nil {
		problem(w, r, e)
		return
	}
	importing := rt.action == "import"
	if e = q.validate(importing); e != nil {
		problem(w, r, e)
		return
	}
	fixedLength := false
	if values, present := r.URL.Query()["download_completion"]; present {
		if len(values) != 1 || values[0] != "fixed-length" {
			problem(w, r, invalid("unknown download completion mode"))
			return
		}
		if importing || q.Destination == nil || q.Destination.Kind != "download" {
			problem(w, r, invalid("download completion mode requires a download export"))
			return
		}
		fixedLength = true
	}
	user := actor.EffectiveUser.ID
	authorize := h.live(r, user)
	if importing {
		endpoint := q.Source
		confirm := q.ConfirmWrite && !auth.RequestIsAgent(r.Context())
		var job transfer.Job
		switch endpoint.Kind {
		case "url":
			job, e = h.o.Service.StartImportURL(r.Context(), rt.connection, user, q.importRequest(), endpoint.signed(), confirm, authorize)
		case "s3":
			job, e = h.o.Service.StartImportS3Source(r.Context(), rt.connection, user, q.importRequest(), transfer.S3Source{S3Object: endpoint.object(), Mode: transfer.S3DownloadMode(endpoint.Mode), MaxBytes: endpoint.MaxBytes}, confirm, authorize)
		case "local_path":
			if e = h.o.Database.RequireLocalPathAccess(r.Context(), rt.connection, user); e != nil {
				problem(w, r, e)
				return
			}
			path, pathErr := h.localPath(endpoint.LocalPath)
			if pathErr != nil {
				problem(w, r, pathErr)
				return
			}
			// Actual DB operation permission is checked before touching host files.
			node := "db:" + q.Database
			if e = h.o.Database.Authorize(r.Context(), rt.connection, user, &node, "db_data"); e != nil {
				problem(w, r, e)
				return
			}
			var result rawtransfer.RawResult
			e = h.o.Service.RunAuthorized(r.Context(), authorize, func(ctx context.Context) error {
				body := &localInput{path: path}
				var e error
				result, e = h.o.Service.ImportReader(ctx, rt.connection, user, q.importRequest(), body, confirm)
				return e
			})
			if e != nil {
				problem(w, r, e)
			} else {
				writeJSON(w, r, 200, resultDTO(result))
			}
			return
		default:
			problem(w, r, invalid("browser uploads use the transfers/upload multipart route"))
			return
		}
		if e != nil {
			problem(w, r, e)
		} else {
			writeJSON(w, r, 202, job)
		}
		return
	}
	endpoint := q.Destination
	switch endpoint.Kind {
	case "url":
		job, e := h.o.Service.StartExportURL(r.Context(), rt.connection, user, q.exportRequest(), endpoint.signed(), authorize)
		if e != nil {
			problem(w, r, e)
		} else {
			writeJSON(w, r, 202, job)
		}
	case "s3":
		job, e := h.o.Service.StartExportS3(r.Context(), rt.connection, user, q.exportRequest(), endpoint.destination(), authorize)
		if e != nil {
			problem(w, r, e)
		} else {
			writeJSON(w, r, 202, job)
		}
	case "download":
		if !fixedLength {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="clickhouse-export.bin"`)
			w.Header().Set("Trailer", "X-Otto-Transfer-Completion")
		}
		writer := &responseWriter{ResponseWriter: w}
		var result rawtransfer.RawResult
		e = h.o.Service.RunAuthorized(r.Context(), authorize, func(ctx context.Context) error {
			writer.ctx = ctx
			stop := context.AfterFunc(ctx, func() {
				if writer.started.Load() {
					_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
				}
			})
			defer stop()
			if fixedLength {
				var err error
				result, err = h.o.Service.ExportWriterPrepared(ctx, rt.connection, user, q.exportRequest(), writer, func(info transfer.ArtifactInfo) error {
					// The original request credential is independent of native DB ownership.
					// Revalidate it after spooling and immediately before metadata publication.
					if err := authorize(ctx); err != nil {
						return err
					}
					if err := ctx.Err(); err != nil {
						return err
					}
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Content-Disposition", `attachment; filename="clickhouse-export.bin"`)
					w.Header().Set("Content-Length", strconv.FormatUint(info.Bytes, 10))
					w.Header().Set("X-Otto-Artifact-Completion", info.Completion)
					return nil
				})
				return err
			}
			var err error
			result, err = h.o.Service.ExportWriter(ctx, rt.connection, user, q.exportRequest(), writer)
			return err
		})
		if e != nil {
			if writer.started.Load() {
				panic(http.ErrAbortHandler)
			}
			clearArtifactHeaders(w.Header())
			if tracked, ok := w.(*trackedResponse); ok {
				tracked.deferredError = e
				return
			}
			problem(w, r, e)
			return
		}
		if !fixedLength {
			w.Header().Set("X-Otto-Transfer-Completion", result.Completion)
		}

	case "local_path":
		h.exportPath(w, r, rt, actor, q, authorize)
	}
}

// Artifact metadata is never retained on prepublication JSON failures.
func clearArtifactHeaders(header http.Header) {
	for _, name := range []string{"Content-Disposition", "Content-Length", "Trailer", "X-Otto-Artifact-Completion", "X-Otto-Transfer-Completion"} {
		header.Del(name)
	}
}

type responseWriter struct {
	http.ResponseWriter
	ctx     context.Context
	started atomic.Bool
}

func (w *responseWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	w.started.Store(true)
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(p)
}
func (h *handler) localPath(raw string) (string, error) {
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if h.o.Home == "" {
			return "", invalid("home expansion is unavailable")
		}
		if raw == "~" {
			return h.o.Home, nil
		}
		return strings.TrimRight(h.o.Home, "/") + "/" + raw[2:], nil
	}
	if strings.HasPrefix(raw, "~") {
		return "", invalid("use ~/ or an explicit local path")
	}
	return raw, nil
}

// A file destination is opened lazily only when verified artifact bytes reach
// the writer. An owned sibling temporary file is published after full success.
type localArtifact struct {
	path string
	file *os.File
}

func (a *localArtifact) Write(p []byte) (int, error) {
	if a.file == nil {
		parent, _ := filepath.Split(a.path)
		if parent == "" {
			parent = "."
		}
		if e := os.MkdirAll(parent, 0755); e != nil {
			return 0, e
		}
		f, e := os.CreateTemp(parent, ".otto-transfer-*")
		if e != nil {
			return 0, e
		}
		a.file = f
	}
	return a.file.Write(p)
}
func (a *localArtifact) close() {
	if a.file != nil {
		_ = a.file.Close()
		_ = os.Remove(a.file.Name())
	}
}
func (h *handler) exportPath(w http.ResponseWriter, r *http.Request, rt route, actor auth.Context, q Request, authorize transfer.LiveAuthorization) {
	user := actor.EffectiveUser.ID
	if e := h.o.Database.RequireLocalPathAccess(r.Context(), rt.connection, user); e != nil {
		problem(w, r, e)
		return
	}
	path, e := h.localPath(q.Destination.LocalPath)
	if e != nil {
		problem(w, r, e)
		return
	}
	artifact := &localArtifact{path: path}
	defer artifact.close()
	var result rawtransfer.RawResult
	e = h.o.Service.RunAuthorized(r.Context(), authorize, func(ctx context.Context) error {
		var e error
		result, e = h.o.Service.ExportWriter(ctx, rt.connection, user, q.exportRequest(), artifact)
		if e != nil {
			return e
		}
		if e = artifact.file.Sync(); e != nil {
			return e
		}
		if e = artifact.file.Close(); e != nil {
			return e
		}
		if q.Destination.Overwrite {
			return os.Rename(artifact.file.Name(), path)
		}
		// Hard-link publication is atomic and refuses an existing destination.
		return os.Link(artifact.file.Name(), path)
	})
	if e != nil {
		if os.IsExist(e) {
			e = core.Error{Kind: core.Conflict, Detail: "local destination already exists"}
		} else {
			var typed core.Error
			if !errors.As(e, &typed) {
				e = core.Error{Kind: core.Invalid, Detail: "local export failed"}
			}
		}
		problem(w, r, e)
	} else {
		writeJSON(w, r, 200, resultDTO(result))
	}
}
func (h *handler) upload(w http.ResponseWriter, r *http.Request, rt route, actor auth.Context) {
	defer r.Body.Close()
	parts, e := r.MultipartReader()
	if e != nil {
		problem(w, r, invalid("multipart/form-data is required"))
		return
	}
	meta, e := parts.NextPart()
	if e != nil || meta.FormName() != "request" {
		problem(w, r, invalid("first multipart part must be request JSON"))
		return
	}
	raw, e := io.ReadAll(io.LimitReader(meta, 65537))
	if e != nil || len(raw) > 65536 {
		problem(w, r, invalid("multipart request JSON exceeds64KiB"))
		return
	}
	_ = meta.Close()
	q, e := decodeBytes(raw)
	if e != nil {
		problem(w, r, e)
		return
	}
	if e = q.validate(true); e != nil || q.Source.Kind != "upload" {
		if e == nil {
			e = invalid("multipart source kind must be upload")
		}
		problem(w, r, e)
		return
	}
	node := "db:" + q.Database
	if e = h.o.Database.Authorize(r.Context(), rt.connection, actor.EffectiveUser.ID, &node, "db_data"); e != nil {
		problem(w, r, e)
		return
	}
	data, e := parts.NextPart()
	if e != nil || data.FormName() != "file" {
		problem(w, r, invalid("second multipart part must be file"))
		return
	}
	var result rawtransfer.RawResult
	e = h.o.Service.RunAuthorized(r.Context(), h.live(r, actor.EffectiveUser.ID), func(ctx context.Context) error {
		var e error
		result, e = h.o.Service.ImportReader(ctx, rt.connection, actor.EffectiveUser.ID, q.importRequest(), &multipartBody{Part: data, raw: r.Body}, q.ConfirmWrite && !auth.RequestIsAgent(ctx))
		return e
	})
	if e != nil {
		problem(w, r, e)
		return
	}
	// Extra fields cannot be retried safely after INSERT; report the partial
	// effect explicitly rather than treating the malformed upload as untouched.
	if extra, e := parts.NextPart(); e != io.EOF {
		_ = extra
		writeJSON(w, r, 400, map[string]any{"error": "unexpected trailing multipart part", "may_have_partial_effects": true})
		return
	}
	writeJSON(w, r, 200, resultDTO(result))
}

type multipartBody struct {
	*multipart.Part
	raw io.ReadCloser
	eof atomic.Bool
}

func (b *multipartBody) Read(p []byte) (int, error) {
	n, e := b.Part.Read(p)
	if e == io.EOF {
		b.eof.Store(true)
	}
	return n, e
}
func (b *multipartBody) Close() error {
	// Part.Close drains the entire untrusted artifact. Abort the raw transport on
	// refusal/cancellation; only a fully consumed part permits trailing validation.
	if !b.eof.Load() {
		return b.raw.Close()
	}
	return nil
}

// Host input opening is delayed until the real DB wrapper has passed resource,
// production-write, native credential and transport checks and starts reading.
type localInput struct {
	mu     sync.Mutex
	path   string
	file   *os.File
	closed bool
}

func (b *localInput) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	if b.file == nil {
		f, e := os.Open(b.path)
		if e != nil {
			b.mu.Unlock()
			return 0, core.Error{Kind: core.Invalid, Detail: "could not open local import path"}
		}
		b.file = f
	}
	file := b.file
	b.mu.Unlock()
	return file.Read(p)
}
func (b *localInput) Close() error {
	b.mu.Lock()
	b.closed = true
	file := b.file
	b.mu.Unlock()
	if file != nil {
		return file.Close()
	}
	return nil
}
