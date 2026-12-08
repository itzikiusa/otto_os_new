package aws

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"otto/internal/core"
)

const s3MinimumPart = uint64(5 * 1024 * 1024)
const s3MaximumPart = uint64(5 * 1024 * 1024 * 1024)

// Current S3 limit: 10,000 parts, each at most 5 GiB (48.8 TiB).
const s3MaximumObject = s3MaximumPart * 10000

type s3CompletedPart struct {
	Number int    `xml:"PartNumber"`
	ETag   string `xml:"ETag"`
}
type s3CompleteParts struct {
	XMLName xml.Name          `xml:"CompleteMultipartUpload"`
	Parts   []s3CompletedPart `xml:"Part"`
}
type s3UploadReply struct {
	XMLName  xml.Name
	UploadID string `xml:"UploadId"`
	ETag     string `xml:"ETag"`
	Code     string `xml:"Code"`
}

func s3CreateOnlyPartSize(length uint64) (uint64, error) {
	if length > s3MaximumObject {
		return 0, invalid("S3 upload exceeds the 10,000-part / 5 GiB per-part limit")
	}
	size := (length + 9999) / 10000
	if size < s3MinimumPart {
		size = s3MinimumPart
	}
	return size, nil
}

// UploadS3CreateOnly publishes an already completed, owned export artifact.
// The original file remains caller-owned. Sections are streamed, never copied
// into a second export file or a part-sized RAM buffer. The high-level CLI's
// successful exit cannot distinguish publication from a conditional skip.
func (s *Service) UploadS3CreateOnly(ctx context.Context, a AccountRow, bucket, key string, body io.ReadCloser, length uint64, contentType, region *string, pathStyle bool) (sent uint64, err error) {
	if e := ValidateS3Bucket(bucket); e != nil {
		return 0, e
	}
	if e := ValidateS3Key(key); e != nil {
		return 0, e
	}
	if strings.HasSuffix(key, "/") {
		return 0, invalid("the object key ends with '/' — add a file name")
	}
	partSize, e := s3CreateOnlyPartSize(length)
	if e != nil {
		return 0, e
	}
	file, ok := body.(*os.File)
	if !ok {
		return 0, invalid("conditional S3 upload requires a completed owned file")
	}
	info, e := file.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() < 0 || uint64(info.Size()) != length {
		return 0, invalid("completed S3 artifact does not match its Content-Length")
	}
	run, cancel := context.WithTimeout(ctx, S3UploadTimeout)
	defer cancel()
	// Reuse the account's configured transport/TLS policy without inheriting the
	// native API client's short metadata timeout. One total upload deadline owns
	// all requests; redirects may not replay a signed request elsewhere.
	client := *s.native.client
	client.Timeout = 0
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	call := func(callCtx context.Context, method string, query url.Values, payload io.Reader, size uint64, headers map[string]string) ([]byte, http.Header, error) {
		headersCopy := map[string]string{}
		if size > 0 || method == http.MethodPost || method == http.MethodPut {
			headersCopy["content-length"] = strconv.FormatUint(size, 10)
		}
		for k, v := range headers {
			headersCopy[k] = v
		}
		signed, e := s.presignS3Request(callCtx, a, S3PresignOptions{Method: method, Bucket: bucket, Key: key, Region: region, ExpiresIn: 3600, Headers: headersCopy, PathStyle: pathStyle}, query)
		if e != nil {
			return nil, nil, e
		}
		req, e := http.NewRequestWithContext(callCtx, method, signed.URL, io.NopCloser(payload))
		if e != nil {
			return nil, nil, invalid("invalid conditional S3 upload request")
		}
		req.ContentLength = int64(size)
		if size == 0 {
			req.Body = http.NoBody
		}
		for k, v := range signed.Headers {
			if k == "host" {
				req.Host = v
			} else {
				req.Header.Set(k, v)
			}
		}
		resp, e := client.Do(req)
		if e != nil {
			return nil, nil, core.Error{Kind: core.Upstream, Detail: "conditional S3 request failed"}
		}
		defer resp.Body.Close()
		raw, e := io.ReadAll(io.LimitReader(resp.Body, 128*1024+1))
		if e != nil || len(raw) > 128*1024 {
			return nil, nil, core.Error{Kind: core.Upstream, Detail: "invalid conditional S3 response"}
		}
		if resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict {
			return nil, nil, core.Error{Kind: core.Conflict, Detail: "S3 conditional publication conflicted with another writer"}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, nil, core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("conditional S3 request returned HTTP %d", resp.StatusCode)}
		}
		return raw, resp.Header, nil
	}
	section := func(offset, size uint64) io.Reader { return io.NewSectionReader(file, int64(offset), int64(size)) }
	if length <= s3MinimumPart {
		headers := map[string]string{"if-none-match": "*"}
		if ct := uploadContentType(contentType); ct != nil {
			headers["content-type"] = *ct
		}
		_, reply, e := call(run, http.MethodPut, nil, section(0, length), length, headers)
		if e != nil {
			return 0, e
		}
		if reply.Get("ETag") == "" {
			return 0, core.Error{Kind: core.Upstream, Detail: "S3 publication omitted its ETag"}
		}
		s.Repo.TouchUsed(run, a.ID)
		return length, nil
	}
	headers := map[string]string{}
	if ct := uploadContentType(contentType); ct != nil {
		headers["content-type"] = *ct
	}
	raw, _, e := call(run, http.MethodPost, url.Values{"uploads": {""}}, strings.NewReader(""), 0, headers)
	if e != nil {
		return 0, e
	}
	var initiated s3UploadReply
	if xml.Unmarshal(raw, &initiated) != nil || initiated.XMLName.Local != "InitiateMultipartUploadResult" || initiated.UploadID == "" {
		return 0, core.Error{Kind: core.Upstream, Detail: "invalid S3 multipart initiation response"}
	}
	owned := true
	defer func() {
		if owned {
			// This invocation aborts only its exact owned UploadId and joins the request
			// synchronously. Parent cancellation cannot suppress this bounded cleanup.
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer stop()
			_, _, abortErr := call(cleanup, http.MethodDelete, url.Values{"uploadId": {initiated.UploadID}}, strings.NewReader(""), 0, nil)
			if abortErr != nil {
				// Preserve the original transfer failure, including its typed conflict,
				// while making remote cleanup uncertainty visible to the caller.
				err = errors.Join(err, fmt.Errorf("S3 multipart abort failed; remote cleanup is unconfirmed: %w", abortErr))
			}
		}
	}()
	complete := s3CompleteParts{Parts: make([]s3CompletedPart, 0, (length+partSize-1)/partSize)}
	for offset := uint64(0); offset < length; {
		n := partSize
		if n > length-offset {
			n = length - offset
		}
		_, reply, e := call(run, http.MethodPut, url.Values{"uploadId": {initiated.UploadID}, "partNumber": {strconv.Itoa(len(complete.Parts) + 1)}}, section(offset, n), n, nil)
		if e != nil {
			return 0, e
		}
		etag := reply.Get("ETag")
		if etag == "" {
			return 0, core.Error{Kind: core.Upstream, Detail: "S3 part response omitted its ETag"}
		}
		complete.Parts = append(complete.Parts, s3CompletedPart{Number: len(complete.Parts) + 1, ETag: etag})
		offset += n
	}
	// Detect local truncation/replacement before committing all streamed sections.
	info, e = file.Stat()
	if e != nil || uint64(info.Size()) != length {
		return 0, invalid("S3 artifact changed during upload")
	}
	raw, e = xml.Marshal(complete)
	if e != nil {
		return 0, internal(e)
	}
	raw, _, e = call(run, http.MethodPost, url.Values{"uploadId": {initiated.UploadID}}, bytes.NewReader(raw), uint64(len(raw)), map[string]string{"if-none-match": "*", "content-type": "application/xml"})
	if e != nil {
		return 0, e
	}
	var final s3UploadReply
	// S3 may return HTTP 200 with an embedded <Error>; success requires the
	// completion document and its ETag, never merely a successful HTTP status.
	if xml.Unmarshal(raw, &final) != nil || final.XMLName.Local != "CompleteMultipartUploadResult" || final.ETag == "" || final.Code != "" {
		if final.Code == "PreconditionFailed" || final.Code == "ConditionalRequestConflict" {
			return 0, core.Error{Kind: core.Conflict, Detail: "S3 conditional publication conflicted with another writer"}
		}
		return 0, core.Error{Kind: core.Upstream, Detail: "S3 multipart completion did not confirm publication"}
	}
	owned = false
	s.Repo.TouchUsed(run, a.ID)
	return length, nil
}
