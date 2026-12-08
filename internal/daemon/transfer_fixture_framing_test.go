package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"testing"
	"time"
)

// The expected body is the existing two-packet protocol, constructed separately
// from the writer under test. HTTP chunk boundaries are not protocol bytes.
func originalTransferFixtureBody(payload []byte) []byte {
	return []byte(`{"packet":"data","data":"` + base64.StdEncoding.EncodeToString(payload) + "\"}\n" +
		fmt.Sprintf("{\"packet\":\"progress\",\"progress\":{\"read_rows\":\"1\",\"read_bytes\":\"%d\",\"result_rows\":\"1\",\"result_bytes\":\"%d\",\"elapsed_ns\":\"100\"}}\n", len(payload), len(payload)))
}

func TestTransferFixtureFramingExactOriginalHTTPBody(t *testing.T) {
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"empty", nil},
		{"one-byte-padding", []byte{0xff}},
		{"two-byte-padding", []byte{0, 0xff}},
		{"three-byte-no-padding", []byte{0, 1, 0xff}},
		{"every-byte-value", all},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := transferProtocolPeer(t, tc.body)
			defer peer.Close()
			client := &http.Client{Timeout: 10 * time.Second}
			response, err := client.Get(peer.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != 200 || response.Header.Get("Content-Type") != "application/x-ndjson; charset=UTF-8; payload=base64" {
				t.Fatalf("fixture protocol headers changed: %d %v", response.StatusCode, response.Header)
			}
			got, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			want := originalTransferFixtureBody(tc.body)
			if !bytes.Equal(got, want) {
				t.Fatalf("original fixture body changed:\n got %q\nwant %q", got, want)
			}
		})
	}
}

func TestTransferFixtureLargeFramingExactOriginalHTTPDigest(t *testing.T) {
	payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 4*1024*1024)
	peer := transferProtocolPeer(t, payload)
	defer peer.Close()
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Get(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("fixture response %d", response.StatusCode)
	}
	sum := sha256.New()
	n, err := io.Copy(sum, response.Body)
	if err != nil {
		t.Fatal(err)
	}
	// Frozen old-body golden, independently derived in GOLDEN-16M.json. Root
	// must first observe this pass against the original formatter before a fix.
	if n != 22369790 || hex.EncodeToString(sum.Sum(nil)) != "581698dff2ba613b02f8025b1bd2ec5fa1b55f688e31b39a5a5ab165889e4caf" {
		t.Fatalf("16MiB fixture body changed: bytes=%d sha256=%x", n, sum.Sum(nil))
	}
}

func TestTransferFixtureLargeFramingAllocationIsBounded(t *testing.T) {
	// This serial test owns no daemon/helper/background fixture. Allocate the
	// original payload outside the measured window; never shrink its coverage.
	payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 4*1024*1024)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	writeTransferProtocolFrames(io.Discard, payload)
	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc
	// A bounded encoder +64KiB output buffer needs much less than1MiB.
	// The old22MiB intermediate/string quoting necessarily exceeds this bound.
	if allocated > 1024*1024 {
		t.Fatalf("fixture framing allocated %d bytes for16MiB payload; want <=1MiB without whole base64/quoted strings", allocated)
	}
}
