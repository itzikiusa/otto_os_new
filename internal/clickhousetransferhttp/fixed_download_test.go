package clickhousetransferhttp

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	transfer "otto/internal/clickhousetransfer"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const fixedDownloadBody = `{"database":"default","statement":"SELECT 1","format":"RowBinary","destination":{"kind":"download"}}`

func TestFixedLengthDownloadVerifiedMetadataEmptyAndLegacyCompatibility(t *testing.T) {
	for _, payload := range [][]byte{nil, {0xff, 0, 1, 2}} {
		peer := framedPeer(t, payload, false)
		f := authenticatedFixture(t, peer.URL)
		server := httptest.NewServer(f.h)
		for _, mode := range []string{"?download_completion=fixed-length", ""} {
			request, _ := http.NewRequest("POST", server.URL+"/api/v1/connections/"+f.conn+"/db/transfers/export"+mode, strings.NewReader(fixedDownloadBody))
			request.Header.Set("Authorization", "Bearer "+f.token)
			request.Header.Set("Content-Type", "application/json")
			response, err := server.Client().Do(request)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || response.StatusCode != 200 || !bytes.Equal(body, payload) || response.Header.Get("Content-Type") != "application/octet-stream" {
				t.Fatal("verified download", response.StatusCode, len(body), err)
			}
			if mode != "" {
				if response.ContentLength != int64(len(payload)) || response.Header.Get("X-Otto-Artifact-Completion") != "framed-final-progress" || response.Header.Get("Content-Length") != strconv.Itoa(len(payload)) || len(response.Trailer) != 0 || len(response.TransferEncoding) != 0 {
					t.Fatal("fixed-length metadata", response.Header, response.ContentLength, response.Trailer, response.TransferEncoding)
				}
			} else if response.Header.Get("X-Otto-Artifact-Completion") != "" || response.Trailer.Get("X-Otto-Transfer-Completion") != "framed-final-progress" {
				t.Fatal("legacy trailer contract changed", response.Header, response.Trailer)
			}
		}
		server.Close()
		peer.Close()
	}
}
func TestFixedLengthDownloadRejectsUnknownModeAndLateEngineErrorWithoutArtifactHeaders(t *testing.T) {
	for _, fail := range []bool{false, true} {
		peer := framedPeer(t, []byte{0xff, 0, 1, 2}, fail)
		f := authenticatedFixture(t, peer.URL)
		mode := "unknown"
		want := 400
		if fail {
			mode = "fixed-length"
			want = 502
		}
		w := f.request("POST", "/api/v1/connections/"+f.conn+"/db/transfers/export?download_completion="+mode, fixedDownloadBody, f.token)
		if w.Code != want || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("X-Otto-Artifact-Completion") != "" || w.Header().Get("Content-Disposition") != "" || w.Header().Get("Trailer") != "" || strings.Contains(w.Body.String(), string([]byte{0xff, 0, 1, 2})) {
			t.Fatal("failure claimed artifact", w.Code, w.Header(), w.Body.String())
		}
		if w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
			t.Fatal("stale artifact length on JSON error", w.Header(), w.Body.Len())
		}
		peer.Close()
	}
}
func TestFixedLengthRealTCPRevocationAndClientCancellationNeverComplete(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(strconv.FormatBool(revoke), func(t *testing.T) {
			payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 4*1024*1024)
			peer := framedPeer(t, payload, false)
			defer peer.Close()
			f := authenticatedFixture(t, peer.URL)
			urls, err := transfer.NewURLTransport(&http.Client{})
			if err != nil {
				t.Fatal(err)
			}
			spools, err := transfer.NewSpooler(filepath.Join(t.TempDir(), "spool"), 32*1024*1024)
			if err != nil {
				t.Fatal(err)
			}
			service, err := transfer.New(transfer.Options{Database: f.o.Database, Store: f.o.Store, URLs: urls, Spools: spools})
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			f.o.Service = service
			f.h, err = New(f.o)
			if err != nil {
				t.Fatal(err)
			}
			finished := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { defer close(finished); f.h.ServeHTTP(w, r) }))
			defer func() { server.CloseClientConnections(); server.Close() }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request, _ := http.NewRequestWithContext(ctx, "POST", server.URL+"/api/v1/connections/"+f.conn+"/db/transfers/export?download_completion=fixed-length", strings.NewReader(fixedDownloadBody))
			request.Header.Set("Authorization", "Bearer "+f.token)
			request.Header.Set("Content-Type", "application/json")
			response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != 200 || response.ContentLength != int64(len(payload)) || response.Header.Get("X-Otto-Artifact-Completion") != "framed-final-progress" {
				t.Fatal("missing prepared verified metadata", response.StatusCode, response.Header)
			}
			if revoke {
				if err := f.repo.Revoke(context.Background(), f.token); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			// Keep the real body unread while revocation/cancel interrupts backpressure.
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("cancelled fixed download stayed blocked")
			}
			body, err := io.ReadAll(response.Body)
			if err == nil || len(body) >= len(payload) || len(response.Trailer) != 0 {
				t.Fatal("truncated body claimed complete artifact", len(body), err, response.Trailer)
			}
		})
	}
}

func TestFixedLengthRevokeAfterSpoolingBeforePublicationReturnsCleanJSON(t *testing.T) {
	base := framedPeer(t, []byte("verified-private-artifact"), false)
	defer base.Close()
	ready := make(chan struct{})
	var revoke func()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-ready
		raw, _ := io.ReadAll(r.Body)
		query := r.URL.Query().Get("query") + string(raw)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		base.Config.Handler.ServeHTTP(w, r)
		if strings.Contains(query, "SELECT 1") {
			revoke()
		}
	}))
	defer peer.Close()
	f := authenticatedFixture(t, peer.URL)
	revoke = func() {
		if err := f.repo.Revoke(context.Background(), f.token); err != nil {
			t.Error(err)
		}
	}
	close(ready)
	w := f.request("POST", "/api/v1/connections/"+f.conn+"/db/transfers/export?download_completion=fixed-length", fixedDownloadBody, f.token)
	if w.Code != 401 || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("X-Otto-Artifact-Completion") != "" || w.Header().Get("Content-Disposition") != "" || w.Header().Get("Trailer") != "" || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
		t.Fatal("revoked unpublished artifact metadata leaked", w.Code, w.Header(), w.Body.String())
	}
}
