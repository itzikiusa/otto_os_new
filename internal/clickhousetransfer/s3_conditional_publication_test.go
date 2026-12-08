package clickhousetransfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/dbdrivers/clickhouse"
)

// The HEAD observes a missing object, but another writer creates it before our
// export publishes. Exercise actual DB/service/AWS signing/HTTP upload rather
// than a signer mock, retaining the concurrent writer unless overwrite is set.
func TestPresignedS3ExportNoOverwriteIsAtomicAtPublication(t *testing.T) {
	for _, tc := range []struct {
		name      string
		overwrite bool
		headers   map[string]string
	}{
		{name: "concurrent-create"},
		{name: "existing-mixed-case-precondition", headers: map[string]string{"If-None-Match": "*"}},
		{name: "explicit-overwrite", overwrite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := []byte{0xff, 0, 1, 2}
			concurrent := []byte("concurrent writer data")
			source := framedPeer(t, payload, false)
			defer source.Close()
			svc, _, conn, user, _ := actualTransferService(t, source.URL)
			defer svc.Close()
			home := t.TempDir()
			object := filepath.Join(home, "object")
			if err := os.WriteFile(object, concurrent, 0600); err != nil {
				t.Fatal(err)
			}
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "PUT" {
					t.Errorf("unexpected publication method %s", r.Method)
					w.WriteHeader(405)
					return
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				if !bytes.Equal(raw, payload) || r.ContentLength != int64(len(payload)) {
					t.Error("actual verified artifact changed")
				}
				if r.Header.Get("If-None-Match") == "*" {
					signed := strings.Split(r.URL.Query().Get("X-Amz-SignedHeaders"), ";")
					found := false
					for _, name := range signed {
						if name == "if-none-match" {
							found = true
						}
					}
					if !found {
						t.Error("conditional publication header was not signed")
						w.WriteHeader(403)
						return
					}
					if _, err := os.Stat(object); err == nil {
						w.WriteHeader(http.StatusPreconditionFailed)
						return
					}
				}
				if err := os.WriteFile(object, raw, 0600); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				w.Header().Set("ETag", `"fixture-upload"`)
			}))
			defer endpoint.Close()
			binary := filepath.Join(home, "private-aws")
			// Simulate the actual race: HEAD's snapshot says missing while a competing
			// object has appeared by the time the response reaches the transfer owner.
			script := `#!/bin/sh
case "$1 $2" in
 's3api head-object') printf 'concurrent writer data' > "$OTTO_TEST_RACE_OBJECT"; printf 'An error occurred (404) when calling HeadObject: Not Found' >&2; exit 254;;
 *) exit 27;;
esac
`
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			account := attachAWS(t, svc, user, endpoint.URL, func() (string, error) { return binary, nil }, []string{"PATH=/usr/bin:/bin", "OTTO_TEST_RACE_OBJECT=" + object})
			_, uploaded, err := svc.ExportS3(context.Background(), conn, user, clickhouse.RawExportRequest{Database: "default", Statement: "SELECT toUInt32(33620223)", Options: clickhouse.RawOptions{Format: "RowBinary"}}, S3Destination{S3Object: S3Object{AccountID: account, Bucket: "fixture-bucket", Key: "race.bin", PathStyle: true, ExpiresIn: 60, Headers: tc.headers}, Mode: S3PresignedPUT, Overwrite: tc.overwrite})
			got, readErr := os.ReadFile(object)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.overwrite {
				if err != nil || uploaded.Bytes != uint64(len(payload)) || !bytes.Equal(got, payload) {
					t.Fatalf("explicit overwrite failed: bytes=%d object=%x error=%v", uploaded.Bytes, got, err)
				}
			} else {
				var conflict *TransferError
				if !errors.As(err, &conflict) || conflict.Status != http.StatusPreconditionFailed {
					t.Fatalf("concurrent object was not conditionally protected: object=%q error=%v", got, err)
				}
				if !bytes.Equal(got, concurrent) {
					t.Fatalf("concurrent object's bytes were overwritten: %q", got)
				}
			}
		})
	}
}
