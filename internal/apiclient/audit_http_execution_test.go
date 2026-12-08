package apiclient

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/core"
	"otto/internal/netguard"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestMultipartCRLFInjectionSanitizedAndSavedExecution(t *testing.T) {
	fields, err := json.Marshal([]map[string]any{
		{"key": "{{text_key}}", "type": "text", "value": "safe-value"},
		{"key": "{{file_key}}", "type": "file", "filename": "{{evil_name}}", "value": base64.StdEncoding.EncodeToString([]byte("%PDF-1.7"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{
		"text_key":  "note\r\nX-Injected-Text: evil",
		"file_key":  "doc\r\nX-Injected-Key: evil",
		"evil_name": "report\r\nX-Injected-File: evil\r\n.pdf",
	}
	body, ct, err := prepareBody(ExecuteRequest{BodyMode: "multipart", Body: string(fields)}, vars)
	if err != nil {
		t.Fatalf("prepareBody failed: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "multipart/form-data" || params["boundary"] == "" {
		t.Fatalf("unexpected content-type %q err=%v", ct, err)
	}
	mr := multipart.NewReader(strings.NewReader(body), params["boundary"])
	partCount := 0
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("NextPart failed: %v", err)
		}
		partCount++
		for _, bad := range []string{"X-Injected-Text", "X-Injected-Key", "X-Injected-File"} {
			if p.Header.Get(bad) != "" {
				t.Fatalf("CRLF injection created header %s=%q", bad, p.Header.Get(bad))
			}
		}
		if partCount == 2 {
			if p.Header.Get("Content-Type") != "application/pdf" {
				t.Fatalf("expected application/pdf MIME for .pdf suffix, got %q", p.Header.Get("Content-Type"))
			}
			if strings.ContainsAny(p.FileName(), "\r\n") || strings.ContainsAny(p.FormName(), "\r\n") {
				t.Fatalf("raw CR/LF survived in multipart header params: name=%q filename=%q", p.FormName(), p.FileName())
			}
		}
	}
	if partCount != 2 {
		t.Fatalf("expected 2 parts, got %d", partCount)
	}

	// Legacy k=v&... multipart path must also sanitize CR/LF in keys.
	legacyBody, legacyCT, err := prepareBody(ExecuteRequest{BodyMode: "multipart", Body: "k%0D%0AX-Legacy:1=val"}, nil)
	if err != nil {
		t.Fatalf("legacy multipart failed: %v", err)
	}
	_, legacyParams, err := mime.ParseMediaType(legacyCT)
	if err != nil {
		t.Fatal(err)
	}
	lmr := multipart.NewReader(strings.NewReader(legacyBody), legacyParams["boundary"])
	lp, err := lmr.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if lp.Header.Get("X-Legacy") != "" {
		t.Fatalf("legacy multipart key injected header: %+v", lp.Header)
	}

	// End-to-end saved request execution substitutes {{var}} in multipart filename and MIME.
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var gotFilename, gotMIME string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mr, err := q.MultipartReader()
		if err != nil {
			t.Errorf("MultipartReader: %v", err)
			return
		}
		p, err := mr.NextPart()
		if err != nil {
			t.Errorf("NextPart: %v", err)
			return
		}
		gotFilename = p.FileName()
		gotMIME = p.Header.Get("Content-Type")
		_, _ = io.WriteString(w, "uploaded")
	}))
	defer server.Close()

	savedFields, err := json.Marshal([]map[string]any{
		{"key": "file", "type": "file", "filename": "{{report_name}}.pdf", "value": base64.StdEncoding.EncodeToString([]byte("%PDF-1.7"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := r.SaveRequest(context.Background(), "w1", "", UpsertRequest{
		Name:     "UploadReport",
		Method:   "POST",
		URL:      server.URL + "/upload",
		BodyMode: "multipart",
		Body:     string(savedFields),
	})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	out, err := e.RunSaved(context.Background(), "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{
		Confirm: true,
		Vars:    map[string]any{"report_name": "q4-summary"},
	})
	if err != nil || out.Response.Status != 200 || gotFilename != "q4-summary.pdf" || gotMIME != "application/pdf" {
		t.Fatalf("saved multipart failed: out=%+v err=%v filename=%q mime=%q", out, err, gotFilename, gotMIME)
	}
}

func TestTLSCertErrorClassificationAndSavedTLSVerifyMode(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name      string
		err       error
		wantSub   string
		forbidSub string
	}{
		{
			name:      "unknown-authority",
			err:       x509.UnknownAuthorityError{},
			wantSub:   "TLS certificate problem: it is signed by an unknown authority",
			forbidSub: "timeout",
		},
		{
			name:      "hostname-mismatch",
			err:       x509.HostnameError{Host: "api.example", Certificate: &x509.Certificate{}},
			wantSub:   "TLS certificate problem: it is not valid for this host name",
			forbidSub: "timeout",
		},
		{
			name:      "expired",
			err:       x509.CertificateInvalidError{Reason: x509.Expired, Cert: &x509.Certificate{NotBefore: now.Add(-2 * time.Hour), NotAfter: now.Add(-time.Hour)}},
			wantSub:   "TLS certificate problem: it has expired",
			forbidSub: "timeout",
		},
		{
			name:      "not-yet-valid",
			err:       x509.CertificateInvalidError{Reason: x509.Expired, Cert: &x509.Certificate{NotBefore: now.Add(time.Hour), NotAfter: now.Add(2 * time.Hour)}},
			wantSub:   "TLS certificate problem: it is not valid yet",
			forbidSub: "timeout",
		},
		{
			name:    "timeout",
			err:     context.DeadlineExceeded,
			wantSub: "request timeout 1500 ms",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := describeSendError(tc.err, 1500)
			if got == nil || !strings.Contains(got.Error(), tc.wantSub) {
				t.Fatalf("got %v, want substring %q", got, tc.wantSub)
			}
			if tc.forbidSub != "" && strings.Contains(strings.ToLower(got.Error()), tc.forbidSub) {
				t.Fatalf("error %q unexpectedly contained %q", got.Error(), tc.forbidSub)
			}
		})
	}

	// End-to-end saved request: strict TLS fails with structured TLS problem (not timeout),
	// while saved extras.settings.tls_verify=false succeeds without weakening strict requests.
	r := testRepo(t)
	allowLocal(t, r, "w1")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		_, _ = io.WriteString(w, "tls-ok")
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})

	strictSaved, err := r.SaveRequest(context.Background(), "w1", "", UpsertRequest{
		Name:   "StrictTLS",
		Method: "GET",
		URL:    server.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.RunSaved(context.Background(), "w1", strictSaved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
	var coreErr core.Error
	if !errors.As(err, &coreErr) || coreErr.Kind != core.Upstream {
		t.Fatalf("expected core.Upstream on TLS failure, got %#v", err)
	}
	if !strings.Contains(coreErr.Detail, "TLS certificate problem:") || strings.Contains(strings.ToLower(coreErr.Detail), "timeout") {
		t.Fatalf("unexpected TLS error detail: %q", coreErr.Detail)
	}

	insecureSaved, err := r.SaveRequest(context.Background(), "w1", "", UpsertRequest{
		Name:   "InsecureTLS",
		Method: "GET",
		URL:    server.URL,
		Extras: map[string]any{"settings": map[string]any{"tls_verify": false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.RunSaved(context.Background(), "w1", insecureSaved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
	if err != nil || out.Response.Status != 200 || out.Response.Body != "tls-ok" {
		t.Fatalf("saved tls_verify=false failed: out=%+v err=%v", out, err)
	}
	// Verify strict request is still rejected after an insecure request populated settings cache.
	if _, err := e.RunSaved(context.Background(), "w1", strictSaved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{}); err == nil {
		t.Fatal("strict TLS request succeeded after tls_verify=false request")
	}
}

func TestCredentialedBackslashRedirectDowngradeAndGuardedSSRFTrace(t *testing.T) {
	// 1. WHATWG backslash redirect must NOT bypass credentialRedirectPolicy.
	policy := credentialRedirectPolicy(netguard.SourceRedirectPolicy)
	originURL, _ := url.Parse("https://trusted.example/start")
	// Simulate net/http's RFC3986 resolution of Location: /\evil.example/steal as a same-host path.
	rfc3986URL, _ := url.Parse(`https://trusted.example/\evil.example/steal`)
	firstReq := &http.Request{URL: originURL}
	nextReq := &http.Request{
		URL:    rfc3986URL,
		Header: http.Header{"X-API-Key": {"synthetic-key"}},
		Response: &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {`/\evil.example/steal`}},
			Request:    firstReq,
		},
	}
	if err := policy(nextReq, []*http.Request{firstReq}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("WHATWG backslash redirect bypassed credentialRedirectPolicy: err=%v url=%s", err, nextReq.URL)
	}
	note := unfollowedRedirectNote(http.StatusFound, originURL, `/\evil.example/steal`, true, false)
	if !strings.Contains(note, "evil.example") || !strings.Contains(note, "carries credentials") {
		t.Fatalf("missing backslash redirect note: %q", note)
	}

	// 2. HTTPS -> HTTP downgrade after HTTP -> HTTPS upgrade must be stopped for credentialed requests.
	hop0, _ := url.Parse("http://trusted.example/start")
	hop1, _ := url.Parse("https://trusted.example/secure")
	hop2, _ := url.Parse("http://trusted.example/downgrade")
	downgradeReq := &http.Request{
		URL:    hop2,
		Header: http.Header{"X-API-Key": {"synthetic-key"}},
		Response: &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {"http://trusted.example/downgrade"}},
			Request:    &http.Request{URL: hop1},
		},
	}
	if err := policy(downgradeReq, []*http.Request{{URL: hop0}, {URL: hop1}}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("HTTPS->HTTP downgrade after upgrade was not stopped: err=%v", err)
	}

	// 3. Guarded (!allow_local) redirect to literal private IP stops at 302 with SSRF trace note.
	r := testRepo(t)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		hits.Add(1)
		http.Redirect(w, q, "http://127.0.0.1/private", http.StatusFound)
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	e.guard = &netguard.Guard{
		Resolver: fixtureResolver{},
		Proxy:    func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}
	resp, err := e.Execute(context.Background(), "w1", "alice", ExecuteRequest{Method: "GET", URL: "http://public.example/start"})
	if err != nil || resp.Status != http.StatusFound || hits.Load() != 1 {
		t.Fatalf("guarded literal SSRF redirect failed: resp=%+v err=%v hits=%d", resp, err, hits.Load())
	}
	foundSSRFNote := false
	for _, step := range resp.Trace {
		if step.Label == "Redirect not followed" && strings.Contains(step.Detail, "blocked address (SSRF guard)") {
			foundSSRFNote = true
		}
	}
	if !foundSSRFNote {
		t.Fatalf("missing SSRF redirect trace note: %+v", resp.Trace)
	}
}

func TestGzipDeflateZipBombCapAndNonUTF8CharsetDecoding(t *testing.T) {
	gzipBytes := func(raw []byte) []byte {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	zlibBytes := func(raw []byte) []byte {
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		if _, err := zw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	rawDeflateBytes := func(raw []byte) []byte {
		var buf bytes.Buffer
		fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := fw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	largePayload := bytes.Repeat([]byte("a"), 600*1024)
	largeGzip := gzipBytes(largePayload)
	bombGzip := gzipBytes(make([]byte, maxInlineBody+1024*1024))
	latin1Raw := []byte{'c', 'a', 'f', 0xe9}
	utf16LERaw := []byte{'H', 0x00, 'i', 0x00}
	utf8Unicode := "日本語🎉"

	r := testRepo(t)
	allowLocal(t, r, "w1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch q.URL.Path {
		case "/gzip-empty-chunked":
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
		case "/gzip-truncated":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(largeGzip)
		case "/gzip-bomb":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(bombGzip)
		case "/deflate-zlib":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", "deflate")
			_, _ = w.Write(zlibBytes([]byte("zlib-ok")))
		case "/deflate-raw":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Encoding", "deflate")
			_, _ = w.Write(rawDeflateBytes([]byte("raw-deflate-ok")))
		case "/latin1":
			w.Header().Set("Content-Type", "text/plain; charset=iso-8859-1")
			_, _ = w.Write(latin1Raw)
		case "/utf16le":
			w.Header().Set("Content-Type", "text/plain; charset=utf-16le")
			_, _ = w.Write(utf16LERaw)
		case "/utf8":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, utf8Unicode)
		}
	}))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	ctx := context.Background()

	// 1. Empty chunked gzip succeeds with empty body.
	resp, err := e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/gzip-empty-chunked"})
	if err != nil || resp.Status != 200 || resp.Body != "" || resp.SizeBytes != 0 {
		t.Fatalf("empty chunked gzip failed: resp=%+v err=%v", resp, err)
	}

	// 2. Deflate (both zlib-wrapped and raw RFC 1951).
	for path, want := range map[string]string{"/deflate-zlib": "zlib-ok", "/deflate-raw": "raw-deflate-ok"} {
		resp, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + path})
		if err != nil || resp.Body != want {
			t.Fatalf("%s failed: resp=%+v err=%v", path, resp, err)
		}
	}

	// 3. Gzip 600 KiB payload truncates preview at 512 KiB and parks full decompressed bytes.
	resp, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/gzip-truncated"})
	if err != nil || resp.TooLarge || !resp.Truncated || len(resp.Body) != maxTextDisplay || resp.SizeBytes != int64(len(largePayload)) || resp.BodyID == nil {
		t.Fatalf("gzip truncated failed: status=%d tooLarge=%v truncated=%v bodyLen=%d size=%d bodyID=%v err=%v", resp.Status, resp.TooLarge, resp.Truncated, len(resp.Body), resp.SizeBytes, resp.BodyID, err)
	}
	raw, _, err := e.RawBody("w1", "alice", *resp.BodyID)
	if err != nil || !bytes.Equal(raw, largePayload) {
		t.Fatalf("parked gzip body mismatch: len=%d err=%v", len(raw), err)
	}

	// 4. Gzip zip-bomb (> 25 MiB decompressed) is capped at maxInlineBody+1 with TooLarge=true.
	resp, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/gzip-bomb"})
	if err != nil || !resp.TooLarge || resp.Truncated || resp.Body != "" || resp.BodyID != nil || resp.SizeBytes != maxInlineBody+1 {
		t.Fatalf("gzip zip-bomb was not capped cleanly: resp=%+v err=%v", resp, err)
	}

	// 5. ISO-8859-1 decoded accurately, parked as raw bytes, and preserved in history.
	resp, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/latin1"})
	if err != nil || resp.Body != "café" || resp.BodyID == nil || resp.SizeBytes != int64(len(latin1Raw)) {
		t.Fatalf("latin1 decode failed: resp=%+v err=%v", resp, err)
	}
	raw, ct, err := e.RawBody("w1", "alice", *resp.BodyID)
	if err != nil || !bytes.Equal(raw, latin1Raw) || ct == nil || !strings.Contains(*ct, "iso-8859-1") {
		t.Fatalf("latin1 parked raw bytes mismatch: raw=%x ct=%v err=%v", raw, ct, err)
	}
	rows, err := r.ListHistory(ctx, "w1", HistoryQuery{Q: "/latin1", Limit: 1})
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListHistory failed: rows=%v err=%v", rows, err)
	}
	histResp, _ := rows[0].Response.(map[string]any)
	if histResp["body"] != "café" || histResp["content_type"] != "text/plain; charset=iso-8859-1" {
		t.Fatalf("latin1 history mismatch: %+v", histResp)
	}

	// 6. UTF-16LE decoded accurately AND parked as raw bytes even though utf8.Valid(raw) is true.
	if !utf8.Valid(utf16LERaw) {
		t.Fatal("fixture assumption violated: utf16LERaw should be valid UTF-8 bytes")
	}
	resp, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/utf16le"})
	if err != nil || resp.Body != "Hi" || resp.BodyID == nil {
		t.Fatalf("utf16le decode/park failed: resp=%+v err=%v", resp, err)
	}
	raw, _, err = e.RawBody("w1", "alice", *resp.BodyID)
	if err != nil || !bytes.Equal(raw, utf16LERaw) {
		t.Fatalf("utf16le parked raw bytes mismatch: raw=%x err=%v", raw, err)
	}

	// 7. Exact UTF-8 Unicode decoded without redundant raw body parking.
	resp, err = e.Execute(ctx, "w1", "alice", ExecuteRequest{Method: "GET", URL: server.URL + "/utf8"})
	if err != nil || resp.Body != utf8Unicode || resp.BodyID != nil {
		t.Fatalf("utf8 unicode failed: resp=%+v err=%v", resp, err)
	}
}
