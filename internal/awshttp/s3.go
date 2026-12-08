package awshttp

import (
	"io"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/aws"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/telemetryrequest"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

func attachmentName(key string) string {
	base := aws.QueueName(key)
	base = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c == '"' || c == '\\' {
			return -1
		}
		return c
	}, base)
	if base == "" {
		return "download"
	}
	return base
}
func (h *Handler) s3Download(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "key", "max_bytes", "region", "inline")
	if !ok {
		return
	}
	key, ok := q.required(w, "key")
	if !ok {
		return
	}
	inline, ok := q.boolean(w, "inline")
	if !ok {
		return
	}
	maxBytes, ok := q.unsigned(w, "max_bytes", 64)
	if !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_read", &bucket)
	if !ok {
		return
	}
	isInline := inline != nil && *inline
	download, e := h.o.Service.DownloadS3WithCap(r.Context(), row, bucket, key, q.str("region"), isInline, maxBytes)
	if e != nil {
		problem(w, r, e)
		return
	}
	body, e := h.guardedBody(r.Context(), download.Body, p["id"], bucket, a.EffectiveUser.ID)
	if e != nil {
		download.Body.Close()
		problem(w, r, e)
		return
	}
	defer body.Close()
	ct := "application/octet-stream"
	if isInline {
		ct = aws.S3InlineContentType(download.Head.ContentType, key)
	} else if download.Head.ContentType != nil {
		ct = *download.Head.ContentType
	}
	disposition := "attachment"
	if isInline {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", disposition+"; filename=\""+attachmentName(key)+"\"")
	w.Header().Set("Content-Length", strconv.FormatUint(download.Head.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'")
	w.WriteHeader(200)
	telemetryrequest.ResponseReady(r.Context(), 200)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if r.Method != "HEAD" {
		_, _ = io.Copy(flushWriter{w}, body)
	}
}
func (h *Handler) s3Buckets(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region", "token", "max")
	if !ok {
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	row, ok := h.account(w, r, a, p["id"], "discover", nil)
	if !ok {
		return
	}
	value, e := h.o.Service.ListS3BucketsPaged(r.Context(), row, aws.S3BucketsQuery{Region: q.str("region"), Token: q.str("token"), Max: max})
	if e != nil {
		problem(w, r, e)
		return
	}
	visible := []aws.S3Bucket{}
	for _, b := range value.Buckets {
		allowed, e := aws.AccessAllowed(r.Context(), h.o.Store, a.EffectiveUser, p["id"], "s3_list", &b.Name)
		if e != nil {
			problem(w, r, e)
			return
		}
		if allowed {
			visible = append(visible, b)
		}
	}
	value.Buckets = visible
	writeJSON(w, r, 200, value)
}
func (h *Handler) s3Objects(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "prefix", "token", "max", "region")
	if !ok {
		return
	}
	max, ok := q.u32(w, "max")
	if !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_list", &bucket)
	if !ok {
		return
	}
	v, e := h.o.Service.ListS3Objects(r.Context(), row, bucket, aws.S3ObjectsQuery{Prefix: q.str("prefix"), Token: q.str("token"), Max: max, Region: q.str("region")})
	reply(w, r, v, e)
}
func (h *Handler) s3Head(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "key", "max_bytes", "region", "inline")
	if !ok {
		return
	}
	key, ok := q.required(w, "key")
	if !ok {
		return
	}
	if _, ok = q.unsigned(w, "max_bytes", 64); !ok {
		return
	}
	if _, ok = q.boolean(w, "inline"); !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_read", &bucket)
	if !ok {
		return
	}
	v, e := h.o.Service.HeadS3(r.Context(), row, bucket, key, q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) s3Preview(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "key", "max_bytes", "region", "inline")
	if !ok {
		return
	}
	key, ok := q.required(w, "key")
	if !ok {
		return
	}
	max, ok := q.unsigned(w, "max_bytes", 64)
	if !ok {
		return
	}
	if _, ok = q.boolean(w, "inline"); !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_read", &bucket)
	if !ok {
		return
	}
	v, e := h.o.Service.PreviewS3(r.Context(), row, bucket, key, max, q.str("region"))
	reply(w, r, v, e)
}
func (h *Handler) s3Delete(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "key", "region", "confirm")
	if !ok {
		return
	}
	key, ok := q.required(w, "key")
	if !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_delete", &bucket)
	if !ok {
		return
	}
	if row.Environment == connectionsrepo.Prod && (q.str("confirm") == nil || *q.str("confirm") != key) {
		problem(w, r, core.Error{Kind: core.Invalid, Detail: "'" + row.Name + "' is a production account — type the object key to confirm the delete"})
		return
	}
	if e := h.o.Service.DeleteS3(r.Context(), row, bucket, key, q.str("region")); e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "aws.s3.delete", "s3://"+bucket+"/"+key, map[string]any{"account_id": p["id"]})
	w.WriteHeader(204)
}
func (h *Handler) s3Presign(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "region")
	if !ok {
		return
	}
	req, ok := decode[aws.S3PresignRequest](w, r, presignSchema, false)
	if !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_read", &bucket)
	if !ok {
		return
	}
	v, e := h.o.Service.PresignS3(r.Context(), row, bucket, req, q.str("region"))
	if e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "aws.s3.presign", "s3://"+bucket+"/"+req.Key, map[string]any{"account_id": p["id"], "expires_at": v.ExpiresAt})
	writeJSON(w, r, 200, v)
}
func uploadTooLarge() error {
	return core.Error{Kind: core.PayloadTooLarge, Detail: "in-app uploads are capped at 5 GiB — use `aws s3 cp` for bigger files"}
}
func (h *Handler) s3Upload(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	q, ok := query(w, r, "key", "region", "overwrite")
	if !ok {
		return
	}
	key, ok := q.required(w, "key")
	if !ok {
		return
	}
	overwrite, ok := q.boolean(w, "overwrite")
	if !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_write", &bucket)
	if !ok {
		return
	}
	if e := aws.ValidateS3Bucket(bucket); e != nil {
		problem(w, r, e)
		return
	}
	if e := aws.ValidateS3Key(key); e != nil {
		problem(w, r, e)
		return
	}
	replace := overwrite != nil && *overwrite
	if !replace {
		exists, e := h.o.Service.S3ObjectExists(r.Context(), row, bucket, key, q.str("region"))
		if e != nil {
			problem(w, r, e)
			return
		}
		if exists {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: "s3://" + bucket + "/" + key + " already exists — confirm to replace it"})
			return
		}
	}
	var contentType *string
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		contentType = &ct
	}
	rawLen := strings.TrimSpace(r.Header.Get("Content-Length"))
	length, e := strconv.ParseUint(strings.TrimPrefix(rawLen, "+"), 10, 64)
	var size uint64
	if e == nil {
		if length > aws.S3UploadCap {
			problem(w, r, uploadTooLarge())
			return
		}
		size, e = h.o.Service.UploadS3Stream(r.Context(), row, bucket, key, r.Body, length, contentType, q.str("region"))
	} else {
		size, e = h.spoolUpload(r, row, bucket, key, contentType, q.str("region"))
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	h.audit(r, a, "aws.s3.upload", "s3://"+bucket+"/"+key, map[string]any{"account_id": p["id"], "bytes": size, "overwrite": replace})
	writeJSON(w, r, 201, aws.S3UploadResponse{Key: key, Size: size})
}
func (h *Handler) spoolUpload(r *http.Request, row aws.AccountRow, bucket, key string, contentType, region *string) (uint64, error) {
	dir, e := aws.OwnedDir(h.o.Service.DataDir(), "tmp")
	if e != nil {
		return 0, e
	}
	path, e := aws.OwnedFile(dir, core.NewID(), "")
	if e != nil {
		return 0, e
	}
	file, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return 0, core.Error{Kind: core.Internal, Detail: "create upload spool file: " + e.Error()}
	}
	defer file.Close()
	defer syscall.Unlink(path)
	var size uint64
	buf := make([]byte, 64*1024)
	for {
		n, readErr := r.Body.Read(buf)
		if n > 0 {
			size += uint64(n)
			if size > aws.S3UploadCap {
				return 0, uploadTooLarge()
			}
			if _, e = file.Write(buf[:n]); e != nil {
				return 0, core.Error{Kind: core.Internal, Detail: "write upload spool file: " + e.Error()}
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return 0, core.Error{Kind: core.Invalid, Detail: "upload interrupted: " + readErr.Error()}
			}
			break
		}
	}
	if e = file.Close(); e != nil {
		return 0, core.Error{Kind: core.Internal, Detail: "flush upload spool file: " + e.Error()}
	}
	if e = h.o.Service.UploadS3File(r.Context(), row, bucket, key, path, contentType, region); e != nil {
		return 0, e
	}
	return size, nil
}
func (h *Handler) s3DownloadTo(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	req, ok := decode[aws.S3DownloadToRequest](w, r, downloadToSchema, false)
	if !ok {
		return
	}
	bucket := p["bucket"]
	row, ok := h.account(w, r, a, p["id"], "s3_read", &bucket)
	if !ok {
		return
	}
	v, e := h.o.Service.StartS3Download(r.Context(), row, bucket, req)
	reply(w, r, v, e)
}
func (h *Handler) s3DownloadJob(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, e := h.o.Service.S3DownloadStatus(p["id"], p["job"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if _, ok := h.account(w, r, a, p["id"], "s3_read", &v.Bucket); !ok {
		return
	}
	writeJSON(w, r, 200, v)
}
func (h *Handler) s3Cancel(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	v, e := h.o.Service.S3DownloadStatus(p["id"], p["job"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if _, ok := h.account(w, r, a, p["id"], "s3_read", &v.Bucket); !ok {
		return
	}
	v, e = h.o.Service.CancelS3Download(p["id"], p["job"])
	reply(w, r, v, e)
}

type flushWriter struct{ http.ResponseWriter }

func (w flushWriter) Write(p []byte) (int, error) {
	n, e := w.ResponseWriter.Write(p)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	return n, e
}
