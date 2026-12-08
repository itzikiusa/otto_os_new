package clickhousetransfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/dbdrivers/clickhouse"
)

func TestPreparedExportMetadataOnlyAfterVerifiedSpoolBeforeBytes(t *testing.T) {
	for _, payload := range [][]byte{nil, {0xff, 0, 1, 2}} {
		for _, fail := range []bool{false, true} {
			peer := framedPeer(t, payload, fail)
			service, _, connection, user, _ := actualTransferService(t, peer.URL)
			var out bytes.Buffer
			calls := 0
			result, err := service.ExportWriterPrepared(context.Background(), connection, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "RowBinary"}}, &out, func(info ArtifactInfo) error {
				calls++
				if out.Len() != 0 || info.Bytes != uint64(len(payload)) || info.Completion != "framed-final-progress" {
					t.Fatal("speculative preparation", out.Len(), info)
				}
				return nil
			})
			service.Close()
			peer.Close()
			if fail {
				if err == nil || calls != 0 || out.Len() != 0 {
					t.Fatal("failed query prepared/published artifact", err, calls, out.Len())
				}
			} else if err != nil || calls != 1 || !bytes.Equal(out.Bytes(), payload) || result.Completion != "framed-final-progress" {
				t.Fatal("prepared export mismatch", err, calls, result)
			}
		}
	}
}
func TestPreparedExportFreshPolicyAndPrepareFailureEmitNothing(t *testing.T) {
	base := framedPeer(t, []byte("verified"), false)
	defer base.Close()
	var retire atomic.Bool
	var revoke func()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		query := r.URL.Query().Get("query") + string(raw)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		base.Config.Handler.ServeHTTP(w, r)
		if retire.Load() && strings.Contains(query, "SELECT 1") {
			revoke()
		}
	}))
	defer peer.Close()
	service, store, connection, user, _ := actualTransferService(t, peer.URL)
	defer service.Close()
	revoke = func() {
		if _, err := store.Writer.Exec("UPDATE users SET disabled=1 WHERE id=?", user); err != nil {
			t.Error(err)
		}
	}
	var out bytes.Buffer
	refused := errors.New("private prepare refusal")
	_, err := service.ExportWriterPrepared(context.Background(), connection, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "RowBinary"}}, &out, func(ArtifactInfo) error { return refused })
	if !errors.Is(err, refused) || out.Len() != 0 {
		t.Fatal("preparation error emitted bytes", err, out.Len())
	}
	// Retire the identity after real query generation, before its HTTP completion.
	retire.Store(true)
	called := false
	_, err = service.ExportWriterPrepared(context.Background(), connection, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT 1", Options: clickhouse.RawOptions{Format: "RowBinary"}}, &out, func(ArtifactInfo) error { called = true; return nil })
	if err == nil || called || out.Len() != 0 {
		t.Fatal("retired user prepared artifact", err, called, out.Len())
	}
}
